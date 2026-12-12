// 基础设施域路由：上传管理（10 操作 + 删除）。
//
// 约定（见 internal/router/registry.go）：
//   - 本文件只注册上传域，不触碰其它域；
//   - 中间件链由 infraChain 统一构造：JWT 强制鉴权 + RBAC 权限点（OR 语义）；
//   - NoAuth 端点（/upload/config、/upload/info/:id）不加鉴权中间件，对齐原 @NoAuth。
package router

import (
	"os"

	"github.com/SugarLess-CN/fantwo-core/internal/config"
	"github.com/SugarLess-CN/fantwo-core/internal/handler"
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/authtoken"
	"github.com/SugarLess-CN/fantwo-core/internal/service/infra"
	"github.com/gin-gonic/gin"
)

// infraUploadService 进程内单例：避免每个请求重复加载配置/初始化 S3 客户端。
var infraUploadSingleton *infra.Infra

// infraUploadSvc 取上传服务单例（首次调用时按配置构造）。
func infraUploadSvc(opt Option) *infra.Infra {
	if infraUploadSingleton == nil {
		cfg := config.LoadInfra()
		infraUploadSingleton = infra.New(opt.DB, cfg)
		if opt.Redis != nil {
			infraUploadSingleton = infraUploadSingleton.WithRedis(opt.Redis)
		}
		// 水印参数来自 config 表（与系统配置域共用同一服务实例）
		infraUploadSingleton = infraUploadSingleton.WithConfigService(infraConfigSvc(opt))
	}
	return infraUploadSingleton
}

// infraChain 构造「强制鉴权 + 权限点」中间件链；perms 为空表示仅需登录。
// opt.Signer 为 nil（测试/降级）时跳过 JWT，但仍保留权限点校验（无 claims 即 401）。
func infraChain(opt Option, perms ...string) []gin.HandlerFunc {
	chain := make([]gin.HandlerFunc, 0, 2)
	if opt.Signer != nil {
		chain = append(chain, middleware.JWTAuthV2(opt.Signer, authtoken.NewRedisStore(opt.Redis)))
	}
	if len(perms) > 0 {
		chain = append(chain, middleware.RequirePermissions(perms...))
	}
	return chain
}

// RegisterUploadRoutes 注册上传管理路由（挂载在 /api/v1 下）。
func RegisterUploadRoutes(v1 *gin.RouterGroup, opt Option) {
	svc := infraUploadSvc(opt)
	h := handler.NewUploadHandler(svc)

	// 本地存储：暴露静态文件路由。
	//
	// **对外路径是 /uploads/\*\*（不带 /api/v1）** —— 用户 2026-11-28 指定：
	// 上传产物地址不要出现 /api/v1 这样的中间路径。同时保留 /api/v1/uploads/\*\*
	// 作为**存量兼容**（老数据里存的是旧 URL，删掉会让历史图片全部 404）。
	if dir := svc.LocalDir(); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err == nil {
			// 存量兼容：数据库里老数据存的是 /api/v1/uploads/... ，
			// 保留这条路由否则历史图片全部 404。
			// **新写入的 URL 只用 /uploads/**（见 RegisterPublicUploads）。
			v1.Static("/uploads", dir)
		}
	}

	g := v1.Group("/upload")

	// 公开端点（对齐原 @NoAuth）
	g.GET("/config", h.Config)

	// 需登录 + 权限点
	// 详情（T-54 收紧）：改前是 NoAuth，任何人凭 ID 可读任意记录。
	// 现在仅要求登录；有 upload:delete 者可看任意记录，其余只能看自己的（handler 内判断，无权返回 404）。
	g.GET("/info/:id", append(infraChain(opt), h.Info)...)
	// 列表：仅要求登录；有 upload:delete 者看全站，其余只看自己（handler 内降级）
	g.GET("", append(infraChain(opt), h.List)...)
	g.POST("/file", append(infraChain(opt, "upload:create"), h.UploadFile)...)
	g.POST("/avatar", append(infraChain(opt, "upload:create"), h.UploadAvatar)...)
	g.POST("/presign", append(infraChain(opt, "upload:create"), h.Presign)...)
	g.POST("/confirm", append(infraChain(opt, "upload:create"), h.Confirm)...)

	// 管理端点
	g.GET("/migration/stats", append(infraChain(opt, "upload:delete"), h.MigrationStats)...)
	g.POST("/migration/process", append(infraChain(opt, "upload:delete"), h.MigrationProcess)...)
	g.POST("/migration/metadata", append(infraChain(opt, "upload:delete"), h.MigrationMetadata)...)
	// 删除（T-54）：改前只允许 upload:delete（管理员），普通用户连自己的都删不了。
	// 现在仅需登录；有 upload:delete 者可删任意记录，其余只能删自己上传的（service 内锁行校验，403）。
	g.DELETE("/:id", append(infraChain(opt), h.Remove)...)
}

// RegisterPublicUploads 在**根路径**挂载 /uploads/** 静态文件服务。
//
// 为什么需要单独一个函数：`RegisterUploadRoutes` 拿到的是 `/api/v1` group，
// 而 gin 的 RouterGroup 无法跳出自身前缀（`v1.Static("/uploads", dir)` 必然拼成
// `/api/v1/uploads`）。要挂根级路径只能拿到 `*gin.Engine`，所以由 router.go 直接调用。
//
// 用户 2026-11-28 指定：上传产物对外地址**不带 /api/v1 这类中间路径**。
// 配合 `Infra.uploadURL()` + `Infra.localURL()`，出参 URL 形如：
//
//	https://testend.cerylab.com/uploads/2026/11/28/ab/cd/xxx.png
func RegisterPublicUploads(r *gin.Engine, opt Option) {
	svc := infraUploadSvc(opt)
	dir := svc.LocalDir()
	if dir == "" {
		// S3 驱动：文件不在本地，静态服务无意义（URL 由 s3AccessURL 生成）。
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		if opt.Logger != nil {
			opt.Logger.Warn("创建上传目录失败，静态文件路由未挂载: " + err.Error())
		}
		return
	}
	r.Static("/uploads", dir)
}
