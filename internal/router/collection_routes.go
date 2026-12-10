// 内容域路由：合集管理（10 操作 + 合集内重排 1）。
package router

import (
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/authtoken"
	"github.com/gin-gonic/gin"
)

// RegisterCollectionRoutes 注册合集管理路由。
func RegisterCollectionRoutes(v1 *gin.RouterGroup, opt Option) {
	h := contentHandlers(opt).Collection
	auth := authMid(opt)
	optAuth := middleware.OptionalAuthV2(opt.Signer, authtoken.NewRedisStore(opt.Redis))

	g := v1.Group("/collection", auth)

	g.POST("", h.Create)
	g.GET("", h.List)

	// 公开只读查询（F-022，2026-12-10）：**未登录可用**。
	//
	// 合集是**作者对作品的编排**，不是浏览者的收藏 ——
	// 「这篇文章属于哪个合集」与访客是谁无关，游客同样该看得到。
	// 改前这两个端点跟着 /collection 组挂 auth，导致文章详情页匿名访问 401。
	//
	// 用独立组而非把整个 /collection 放开：写操作（创建/编辑/加删条目）仍必须登录。
	pub := v1.Group("/collection", optAuth)
	pub.GET("/check/:article_id", h.CheckArticle)
	pub.GET("/article/:article_id/info", h.ArticleCollectionInfo)

	g.GET("/:id", h.FindOne)
	g.PATCH("/:id", h.Update)
	g.DELETE("/:id", h.Remove)
	g.GET("/:id/items", h.ListItems)
	g.PUT("/:id/items/order", h.ReorderItems)
	g.POST("/:id/article/:article_id", h.AddArticle)
	g.DELETE("/:id/article/:article_id", h.RemoveArticle)
}
