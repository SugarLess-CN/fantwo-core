// Package router 用户域路由注册（认证 / 用户管理 / 角色 / 权限）。
//
// 路径严格对齐 docs/02（swagger 权威）：
//
//	用户管理 46 操作 → /user**
//	角色管理 10 操作 → /role**
//	权限管理 5 操作  → /permission**
//	用户认证 8 操作  → /user/certification/**（含公开的类型列表）
//
// 任务书里点名的 /auth/*、/admin/roles*、/admin/permissions/all 在 swagger 中
// 不存在，作为**别名**一并挂载（同一 handler，不引入第二套实现）。
package router

import (
	"context"
	"sync"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/handler"
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/authtoken"
	"github.com/SugarLess-CN/fantwo-core/internal/queue"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
)

// registerUserSubscribersOnce 保证跨域事件订阅只注册一次（多次构造引擎不重复订阅）。
var registerUserSubscribersOnce sync.Once

// RegisterUserRoutes 注册用户域全部路由（认证 / 用户 / RBAC）。
func RegisterUserRoutes(v1 *gin.RouterGroup, opt Option) {
	deps := buildUserDeps(opt)

	authH := handler.NewAuthHandler(service.NewAuthService(deps))
	userH := handler.NewUserHandler(service.NewUserService(deps))
	actionH := handler.NewUserActionHandler(service.NewUserService(deps))
	roleSvc := service.NewRoleService(deps)
	roleH := handler.NewRoleHandler(roleSvc)
	permH := handler.NewPermissionHandler(roleSvc)

	// 推荐接口防刷限流器（T-51）：opt.Redis 为 nil 时不建，checkRecommendRate 放行。
	service.SetRecommendRateLimiter(opt.Redis)

	auth := middleware.JWTAuthV2(opt.Signer, authtoken.NewRedisStore(opt.Redis))
	optAuth := middleware.OptionalAuthV2(opt.Signer, authtoken.NewRedisStore(opt.Redis))
	// canUserRead 已随 GET /user/:id 的公开化一并移除：
	// 该端点现在是 OptionalAuth（对齐原 @NoAuth），不再需要 user:read。
	// 如将来出现其它「读用户」的管理端点，从这里恢复。
	// 注意：`user:update` 只是「改自己资料」的权限点（PATCH /user/profile 用它），
	// 不可用于任何「改他人」的路由 —— 2026-11-25 的 P0 越权写就是这么来的。
	canUserCreate := middleware.RequireAnyPermission("user:create")
	canUserDelete := middleware.RequireAnyPermission("user:delete", "user:manage")
	canUserManage := middleware.RequireAnyPermission("user:manage")
	// canUserWrite 「改自己资料」的权限点；改别人由 service 层的 user:manage 判断兜住。
	canUserWrite := middleware.RequireAnyPermission("user:update", "user:manage")
	// 角色读取分两级（2026-12-22 用户设计）：
	//   role:oneread 普通用户默认拥有 —— 只读「自己所属角色」的详情/菜单；
	//   role:anyread 管理员额外赋予 —— 读任意角色、以及全部角色列表。
	// 详情类单个角色端点用 canRoleOneRead（oneread 或 anyread），归属在 handler 校验；
	// 列表类用 canRoleAnyRead。
	canRoleOneRead := middleware.RequireAnyPermission("role:oneread", "role:anyread")
	canRoleAnyRead := middleware.RequireAnyPermission("role:anyread")
	canRoleCreate := middleware.RequireAnyPermission("role:create")
	canRoleUpdate := middleware.RequireAnyPermission("role:update")
	canRoleDelete := middleware.RequireAnyPermission("role:delete")
	canPermRead := middleware.RequireAnyPermission("permission:read")
	canPermCreate := middleware.RequireAnyPermission("permission:create")
	canPermUpdate := middleware.RequireAnyPermission("permission:update")
	canPermDelete := middleware.RequireAnyPermission("permission:delete")
	canCertAdmin := middleware.RequireAnyPermission("certification:audit", "user:manage")

	// ---------- 认证（公开） ----------
	v1.POST("/user/login", authH.Login)
	v1.POST("/auth/login", authH.Login) // 任务书别名
	v1.POST("/user/register", authH.Register)
	v1.POST("/auth/register", authH.Register) // 任务书别名
	v1.POST("/user/refresh-token", authH.RefreshToken)
	v1.POST("/auth/refresh", authH.RefreshToken) // 任务书别名
	v1.POST("/user/email/verification", authH.SendEmailCode)
	v1.POST("/user/password/reset", authH.ResetPassword)
	v1.POST("/auth/sms/send", authH.SendSmsCode)
	v1.POST("/auth/sms/login", authH.SmsLogin)
	v1.GET("/user/oauth/github/url", authH.GithubURL)
	v1.POST("/user/oauth/github/callback", authH.GithubCallback)
	v1.GET("/user/oauth/github/callback", authH.GithubRedirect)

	// ---------- 第三方登录（T-37c，全部 NoAuth）----------
	//
	// 8 个核心端点，按「平台 / 渠道」分层（docs/14 §8.4 渠道矩阵）：
	//   微信 web（PC 扫码）/ 微信 app（App 内 SDK 把 code 交后端）
	//   QQ  web（网页登录）/ QQ  app（SDK 直接给 access_token，后端必须校验）
	//
	// 为什么微信 app 交 code、QQ app 交 token（不抹平）：见 internal/handler/oauth.go 包注释。
	v1.GET("/user/oauth/wechat/web/url", authH.WechatWebURL)
	v1.POST("/user/oauth/wechat/web/callback", authH.WechatWebCallback)
	v1.GET("/user/oauth/wechat/web/callback", authH.WechatWebRedirect)
	v1.POST("/user/oauth/wechat/app/login", authH.WechatAppLogin)
	v1.GET("/user/oauth/qq/web/url", authH.QQWebURL)
	v1.POST("/user/oauth/qq/web/callback", authH.QQWebCallback)
	v1.GET("/user/oauth/qq/web/callback", authH.QQWebRedirect)
	v1.POST("/user/oauth/qq/app/login", authH.QQAppLogin)

	// ---------- 认证（需登录） ----------
	authGroup := v1.Group("")
	authGroup.Use(auth)
	{
		authGroup.POST("/user/logout", authH.Logout)
		authGroup.POST("/user/logout-all", authH.LogoutAll)
		authGroup.POST("/auth/logout", authH.Logout)        // 任务书别名
		authGroup.POST("/auth/logout-all", authH.LogoutAll) // 任务书别名
		authGroup.POST("/user/password/change", authH.ChangePassword)

		// 第三方账号绑定管理（T-37e，需登录）：查列表 / 解绑 / 绑定到当前用户。
		// 不与上面 NoAuth 的登录端点冲突：登录路径带 /oauth/<平台>/<渠道>/xxx，
		// 这里统一在 /user/oauth/bindings 子树下。
		authGroup.GET("/user/oauth/bindings", authH.OAuthBindingList)
		authGroup.DELETE("/user/oauth/bindings/:provider/:channel", authH.OAuthBindingUnbind)
		authGroup.POST("/user/oauth/bindings/link", authH.OAuthBindingLink)
	}

	// ---------- 用户资料 / 账号 ----------
	me := v1.Group("")
	me.Use(auth)
	{
		me.GET("/user/profile", userH.Profile)
		me.GET("/profile", userH.Profile) // 任务书别名
		me.PATCH("/user/profile", userH.UpdateProfile)
		me.PATCH("/profile", userH.UpdateProfile) // 任务书别名
		me.PATCH("/user/profile/contact", userH.UpdateContact)
		me.POST("/user/profile/phone", userH.BindPhone)
		me.POST("/profile/phone", userH.BindPhone) // 任务书别名
		me.POST("/user/profile/phone/code", userH.SendBindPhoneCode)
		me.POST("/profile/phone/code", userH.SendBindPhoneCode) // 任务书别名
		me.GET("/user/profile/favorites", userH.Favorites)
		me.GET("/profile/favorites", userH.Favorites) // 任务书别名
		// 我的菜单树（swagger /profile/menus；此前未注册）
		me.GET("/profile/menus", roleH.MyMenus)
		me.GET("/user/profile/menus", roleH.MyMenus)
		me.GET("/user/profile/favorites/:product_id", userH.FavoriteDetail)
		me.GET("/profile/favorites/:product_id", userH.FavoriteDetail) // 任务书别名

		// 账号注销三态
		me.POST("/user/account/deletion", userH.DeletionRequest)
		me.GET("/user/account/status", userH.DeletionStatus)
		me.POST("/user/account/deletion/cancel", userH.DeletionCancel)
		me.POST("/account/deletion", userH.DeletionRequest)       // 任务书别名
		me.GET("/account/status", userH.DeletionStatus)           // 任务书别名
		me.POST("/account/deletion/cancel", userH.DeletionCancel) // 任务书别名

		// 用户配置
		me.GET("/user/config", userH.GetConfig)
		me.PATCH("/user/config", userH.UpdateConfig)
		me.PATCH("/user/config/notifications", userH.UpdateNotifications)
		me.PATCH("/user/config/commission", userH.UpdateCommissionSettings)
		me.GET("/user/commission/config", userH.GetCommissionConfig)
		me.POST("/user/commission/config", userH.SetCommissionConfig)
		me.POST("/user/commission/calculate", userH.CalculateCommission)

		// 签到
		me.POST("/user/sign-in", actionH.SignIn)
		me.GET("/user/sign-in/records", actionH.SignInRecords)
		me.GET("/user/sign-in/stats", actionH.SignInStats)

		// 钱包
		me.GET("/user/wallet/balance", actionH.WalletBalance)
		me.GET("/user/wallet/transactions", actionH.WalletTransactions)
		me.GET("/user/wallet/statistics", actionH.WalletStatistics)
		me.POST("/user/wallet/withdraw", actionH.WalletWithdraw)

		// 认证（本人）
		me.POST("/user/certification/apply", actionH.CertApply)
		me.GET("/user/certification/me", actionH.CertMe) // 我的认证记录（列表）
		me.GET("/user/certification/status", actionH.CertStatus)
		me.GET("/user/certification/identity", actionH.CertIdentity)

		// 关注体系（写操作需登录）
		me.POST("/user/:id/follow", actionH.Follow)
		me.POST("/user/:id/unfollow", actionH.Unfollow)
	}

	// 关注体系（读操作，可选登录：用于标注 isFollowing）
	rel := v1.Group("")
	rel.Use(optAuth)
	{
		rel.GET("/user/:id/followers", actionH.Followers)
		rel.GET("/user/:id/followings", actionH.Followings)
		rel.GET("/user/:id/followers/count", actionH.FollowerCount)
		rel.GET("/user/:id/followings/count", actionH.FollowingCount)
		rel.GET("/user/certification/identity/:user_id", actionH.CertIdentityOf)
		// 可申请的认证身份类型（公开，无需登录）—— 2026-12-02：身份有多种且可后台增减
		rel.GET("/user/certification/types", actionH.CertTypes)

		// 用户详情（公开，可选登录）—— 对齐原 NestJS `user.controller.ts:342`：
		//   @Get(":id") @UseGuards(JwtAuthGuard) @NoAuth()
		// 即「游客能看，登录后额外拿到 is_followed / equipped_decorations」。
		//
		// 2026-11-25 曾收紧成 user:read 强制鉴权，但那偏离原契约（原版是 @NoAuth），
		// 且导致「他人主页」对游客 401。此处恢复公开；
		// 敏感字段（Config / Wallet）已在 service.FindUser 里按「是不是自己」收口，
		// 公开不等于泄漏余额 —— 改这里之前先读那段注释。
		rel.GET("/user/:id", userH.FindOne)

		// 用户推荐（T-51，2026-12-10）：**未登录可用**，故挂在 optAuth 组。
		// 登录时额外填 is_followed；游客跳过关注查询。
		// ⚠️ 必须放在 /user/:id **之后**声明 —— gin 静态段优先于通配段，
		// 但显式顺序能让读代码的人一眼看出 /user/recommend/* 不会被 :id 吃掉。
		rel.GET("/user/recommend/recent", userH.RecommendRecent)
		rel.GET("/user/recommend/random", userH.RecommendRandom)

		// sitemap 专用（F-023）：替代原前端调的 GET /user（管理端，需 user:manage）。
		// 只给 id + 时间戳，构建期无 cookie 也能拉；同样放在 /user/:id 之后。
		rel.GET("/user/sitemap", userH.SitemapUsers)
	}

	// ---------- 用户管理（管理员） ----------
	admin := v1.Group("/user")
	admin.Use(auth)
	{
		admin.POST("", canUserCreate, userH.Create)
		// 全站用户列表属管理能力：收紧为 user:manage。
		// 原项目此处是 @NoAuth() 公开列表（会泄露全部用户），我方按安全加固处理；
		// 普通用户查看他人主页仍可走 GET /user/:id（user:read）。
		admin.GET("", canUserManage, userH.FindAll)
		// 修改他人资料属管理能力：必须 user:manage。
		//
		// PATCH /user/:id —— 权限点 `user:update`（**对齐原 NestJS**，2026-11-28 修正）。
		//
		// 历史：2026-11-25 曾收紧成 `user:manage`，理由是「user:update 人人都有 →
		// 任何登录用户都能改任意人资料（含 wallet/roleIds/status）」。那个判断**只看了中间件**，
		// 漏了原版在 service 层还有两道防护：
		//   ① 改别人 → 要 user:manage
		//   ② 改自己非管理员 → 字段白名单（nickname/avatar/username/background/
		//      birth_date/gender/address/description），其余静默剔除
		// 所以原版并没有提权漏洞。过度收紧的副作用是：普通用户按原契约调
		// `PATCH /user/{自己id}` 改头像会 403（用户实测报障）。
		//
		// 现在两层防护已补进 UserService.UpdateUser（含 selfUpdatableFields 白名单），
		// 中间件恢复 user:update。安全性不降，兼容原契约。
		admin.PATCH("/:id", canUserWrite, userH.Update)
		admin.DELETE("/:id", canUserDelete, userH.Remove)
		// GET /user/:id 已移到上方 rel 组（公开 + 可选登录，对齐原 @NoAuth）。
		// 不要在这里重复注册 —— Gin 同 method + 同路径会 panic。
		admin.GET("/:id/membership/check", canUserManage, userH.CheckMembership)
		admin.POST("/membership/batch-check", canUserManage, userH.BatchCheckMembership)
		// 认证审核（管理员）
		admin.GET("/certification/admin/applications", auth, canCertAdmin, actionH.CertApplications)
		admin.PATCH("/certification/admin/applications/:id/audit", canCertAdmin, actionH.CertAudit)
		admin.POST("/certification/admin/applications/:id/revoke", canCertAdmin, actionH.CertRevoke)
	}

	// ---------- 角色管理（10 操作） ----------
	role := v1.Group("/role")
	role.Use(auth)
	{
		role.GET("", canRoleAnyRead, roleH.List)
		role.POST("", canRoleCreate, roleH.Create)
		role.GET("/list", canRoleAnyRead, roleH.ListPaged)
		role.GET("/active", canRoleAnyRead, roleH.Active)
		role.GET("/:id", canRoleOneRead, roleH.FindOne)
		role.PATCH("/:id", canRoleUpdate, roleH.Update)
		role.DELETE("/:id", canRoleDelete, roleH.Remove)
		role.POST("/:id/copy", canRoleCreate, roleH.Copy)
		role.POST("/:id/permissions", canRoleUpdate, roleH.AssignPermissions)
		role.PATCH("/:id/status", canRoleUpdate, roleH.ToggleStatus)
		role.GET("/:id/menus", canRoleOneRead, roleH.Menus)
		role.PUT("/:id/menus", canRoleUpdate, roleH.AssignMenus)
	}

	// ---------- 角色管理（任务书别名 /admin/roles**） ----------
	adminRole := v1.Group("/admin/roles")
	adminRole.Use(auth)
	{
		adminRole.GET("", canRoleAnyRead, roleH.List)
		adminRole.POST("", canRoleCreate, roleH.Create)
		adminRole.GET("/list", canRoleAnyRead, roleH.ListPaged)
		adminRole.GET("/active", canRoleAnyRead, roleH.Active)
		adminRole.GET("/:id", canRoleOneRead, roleH.FindOne)
		adminRole.PATCH("/:id", canRoleUpdate, roleH.Update)
		adminRole.DELETE("/:id", canRoleDelete, roleH.Remove)
		adminRole.POST("/:id/copy", canRoleCreate, roleH.Copy)
		adminRole.PUT("/:id/permissions", canRoleUpdate, roleH.AssignPermissions)
		adminRole.PATCH("/:id/status", canRoleUpdate, roleH.ToggleStatus)
		adminRole.GET("/:id/menus", canRoleOneRead, roleH.Menus)
		adminRole.PUT("/:id/menus", canRoleUpdate, roleH.AssignMenus)
	}

	// ---------- 权限管理（5 操作） ----------
	perm := v1.Group("/permission")
	perm.Use(auth)
	{
		perm.GET("", canPermRead, permH.List)
		perm.POST("", canPermCreate, permH.Create)
		perm.GET("/tree", canPermRead, permH.Tree)
		perm.GET("/:id", canPermRead, permH.FindOne)
		perm.PATCH("/:id", canPermUpdate, permH.Update)
		perm.DELETE("/:id", canPermDelete, permH.Remove)
	}

	// 权限列表别名 GET /admin/permissions/all
	v1.GET("/admin/permissions/all", auth, canPermRead, permH.List)

	// ------------------- 跨域事件订阅（report.handled 封禁 / invite.used 回写） -------------------
	registerUserSubscribersOnce.Do(func() { service.RegisterUserEventSubscribers(deps) })

	// ------------------- 初始化：RBAC 种子（幂等；DB 不可用则跳过） -------------------
	if opt.DB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := roleSvc.InitRBAC(ctx); e != nil {
			if opt.Logger != nil {
				opt.Logger.Warn("RBAC init failed (retry later): " + e.Msg())
			}
		}
	}
}

// RegisterRoleRoutes / RegisterPermissionRoutes 说明：
// 角色与权限路由已由 RegisterUserRoutes 一并注册（同一 RBAC 依赖，拆开注册会
// 因共享中间件与 service 重复构造而不划算）。registry.go 里**只取消**
// RegisterUserRoutes 一行；这两行保持注释，否则 gin 会因重复路由 panic。

// buildUserDeps 由路由 Option 组装 service 依赖。
func buildUserDeps(opt Option) *service.Deps {
	return service.NewDeps(opt.DB, opt.Redis, opt.Signer, userQueueClient(opt), opt.Logger)
}

// userQueueClient 构造 asynq 客户端（Redis 配置缺失时返回 nil，队列功能降级）。
func userQueueClient(opt Option) *asynq.Client {
	if opt.Cfg == nil || opt.Cfg.Redis.Addr == "" {
		return nil
	}
	return queue.NewClient(opt.Cfg.Redis.Addr, opt.Cfg.Redis.Password)
}
