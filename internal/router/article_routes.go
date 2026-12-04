// 内容域路由：文章管理（含点赞/收藏/不喜欢/浏览历史/分享）。
//
// 路由前缀严格对齐原仓库 swagger（全局前缀 /api/v1 + controller path "article"）。
// 鉴权语义对齐原 guard：默认 JwtAuthGuard + @NoAuth() 可选登录 + @Permissions 权限点。
package router

import (
	"sync"

	"github.com/SugarLess-CN/fantwo-core/internal/handler"
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/authtoken"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/response"
	"github.com/SugarLess-CN/fantwo-core/internal/queue"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/gin-gonic/gin"
)

// contentOnce / contentSet 保证五个域共享同一套 handler（懒构造，只建一次）。
var (
	contentOnce sync.Once
	contentSet  *handler.ContentHandlers
)

// contentHandlers 取内容域 handler 集合（懒构造）。
func contentHandlers(opt Option) *handler.ContentHandlers {
	contentOnce.Do(func() {
		contentSet = handler.NewContentHandlers(opt.DB, opt.Logger)
		// 2026-12-02：注入配置读取器，让 cover / images / video_url / 作者头像
		// 这些 URL 字段拼上 upload_url 域名（此前三处 authorBriefDto(a, nil) 传 nil，
		// 所有图片地址都是相对路径 /uploads/...，前端要自己补域名）。
		// 必须在这里注入而不是 NewContentHandlers 里调 infra.Default：
		// Default 是 sync.Once，谁先调谁定 redis —— 装配处没有 redis，
		// 抢先调用会创建一个「无缓存」的配置实例并污染全站单例。
		if cfgSvc := infraConfigSvc(opt); cfgSvc != nil {
			contentSet.BindConfigReader(cfgSvc)
		}
		// 缩略图批量解析器（2026-12-02）：cover / images 带四档缩略图 + 绝对地址。
		// 用同一个 cfgSvc 保证缩略图域名与主图一致。
		contentSet.BindImageResolver(service.NewImageResolver(opt.DB, infraConfigSvc(opt)))
		// 合集导航（2026-12-03）：文章带所属作者合集 + 上一篇/下一篇。
		contentSet.BindCollectionRepository(repository.NewCollectionRepository(opt.DB))
		// 审核提交器：与 audit 域同一构造口径（队列客户端由 Redis 派生）。
		if opt.DB != nil {
			{
				auditSvc := service.NewAuditService(opt.DB, queue.FromRedisClient(opt.Redis))
				if cfgSvc := infraConfigSvc(opt); cfgSvc != nil {
					auditSvc.SetSensitiveChecker(cfgSvc.CheckText)
				}
				contentSet.BindAudit(auditSvc)
			}
			// 热门搜索词走 infra 域 search_logs 真实聚合（无表时内部回退标签/分类合成）。
			contentSet.BindSearchLogs(opt.Redis)
			// /article/search 优先走 ES（ES 未配置/不可用时该服务内部回落 DB）。
			contentSet.BindSearcher(infraSearchSvc(opt))
		}
	})
	return contentSet
}

// authMid 强制鉴权中间件；Signer 未配置时直接 401（避免 nil 解引用）。
func authMid(opt Option) gin.HandlerFunc {
	if opt.Signer == nil {
		return func(c *gin.Context) {
			response.Fail(c, errcode.ErrUnauthorized)
		}
	}
	return middleware.JWTAuthV2(opt.Signer, authtoken.NewRedisStore(opt.Redis))
}

// optionalMid 可选登录中间件；Signer 未配置时注入空身份放行。
func optionalMid(opt Option) gin.HandlerFunc {
	if opt.Signer == nil {
		return func(c *gin.Context) {
			c.Set(middleware.CtxUserKey, nil)
			c.Next()
		}
	}
	return middleware.OptionalAuth(opt.Signer)
}

// noAuthMid 免登录直通（对应原 @NoAuth() 且无需用户身份的端点）。
func noAuthMid(opt Option) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(middleware.CtxUserKey, nil)
		c.Next()
	}
}

// permMid 权限点校验（OR 关系，对齐原 PermissionGuard）。
func permMid(perms ...string) gin.HandlerFunc {
	return middleware.RequirePermissions(perms...)
}

// RegisterArticleRoutes 注册文章管理路由（33 操作）。
func RegisterArticleRoutes(v1 *gin.RouterGroup, opt Option) {
	h := contentHandlers(opt).Article
	auth := authMid(opt)
	opt1 := optionalMid(opt)
	free := noAuthMid(opt)

	g := v1.Group("/article")

	// ---------- 集合与检索（静态路径优先注册） ----------
	g.GET("", opt1, h.List)
	g.POST("", auth, permMid("article:create"), h.Create)
	g.GET("/drafts", auth, h.Drafts)
	g.GET("/search", opt1, h.Search)
	g.GET("/hot-search", opt1, h.HotSearch)
	g.GET("/published/ids", free, h.PublishedIDs)
	g.GET("/recommend/:id", opt1, h.Recommendations)
	g.GET("/author/:id", opt1, h.ByAuthor)

	// ---------- 我的互动列表 ----------
	g.GET("/liked", auth, h.Liked)
	g.GET("/favorited/list", auth, h.FavoritedList)
	g.GET("/disliked/list", auth, h.DislikedList)

	// ---------- 浏览历史 ----------
	g.DELETE("/browse", auth, h.BrowseClear)
	g.GET("/browse/history", auth, h.BrowseHistory)
	g.GET("/browse/stats", auth, h.BrowseStats)
	g.GET("/browse/recent", auth, h.BrowseRecent)
	g.POST("/browse/batch-delete", auth, h.BrowseBatchDelete)
	g.GET("/browse/:article_id", auth, h.BrowseOne)
	g.DELETE("/browse/:article_id", auth, h.BrowseDelete)

	// ---------- 单篇文章：互动 ----------
	g.GET("/:id/like/count", free, h.LikeCount)
	g.GET("/:id/like/status", opt1, h.LikeStatus)
	g.POST("/:id/like", auth, h.Like)
	g.POST("/:id/favorite", auth, h.Favorite)
	g.DELETE("/:id/favorite", auth, h.Unfavorite)
	g.GET("/:id/favorite/status", auth, h.FavoriteStatus)
	g.POST("/:id/dislike", auth, h.Dislike)
	g.DELETE("/:id/dislike", auth, h.CancelDislike)
	g.GET("/:id/dislike/status", auth, h.DislikeStatus)
	g.POST("/:id/share", opt1, h.Share)
	g.POST("/:id/browse/progress", auth, h.BrowseProgress)

	// ---------- 单篇文章：管理端 ----------
	g.PATCH("/:id/featured", auth, h.SetFeatured)
	g.PATCH("/:id/profile-pin", auth, h.SetProfilePin)
	g.GET("/:id", opt1, h.FindOne)
	g.PATCH("/:id", auth, permMid("article:update"), h.Update)
	g.DELETE("/:id", auth, permMid("article:delete"), h.Remove)
}
