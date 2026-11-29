package handler

import (
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/response"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// CollectionHandler 合集管理 HTTP 处理（对齐原 CollectionController）。
type CollectionHandler struct {
	svc *service.CollectionService
	log *zap.Logger
}

// Create 创建合集 POST /collection。
//
//	@Summary	创建合集
//	@Tags		合集
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionDto}
//	@Param		body body dto.CreateCollectionRequest true "请求体"
//	@Router		/collection [post]
//	@ID			CollectionController_create
func (h *CollectionHandler) Create(c *gin.Context) {
	var req service.CreateCollectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		ctFail(c, errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, err.Error()))
		return
	}
	view, e := h.svc.Create(c.Request.Context(), actorOf(c), req)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// List 合集列表 GET /collection。
//
//	@Summary	合集列表
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		user_id query string false "按作者过滤" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		keyword query string false "按名称搜索" example(风景)
//	@Param		sort query string false "排序字段（与 sort_by 同义，交接单里客户端传的是 sort）" enums(sort, latest, itemCount, views) example(latest)
//	@Param		sort_by query string false "排序字段（优先于 sort）：sort=人工排序位(默认)、latest=最新、itemCount=文章数、views=浏览数" enums(sort, latest, itemCount, views) example(latest)
//	@Param		sort_order query string false "排序方向，大小写不敏感，默认 desc" enums(asc, desc) example(desc)
//	@Param		page query integer false "页码" example(1)
//	@Param		limit query integer false "每页条数" example(10)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.CollectionDto}}
//	@Router		/collection [get]
//	@ID			CollectionController_findAll
func (h *CollectionHandler) List(c *gin.Context) {
	page, limit := pageOf(c)
	// sort_by 取值必须是 repository.CollectionListQuery 的 switch 真认的那几个
	// （sort / latest / itemCount / views，另 latest 的旧别名 createdAt），
	// 否则静默落到默认排序 —— 前端只会觉得「排序坏了」（docs/backend-api-gaps.md §二.6）。
	sortBy := strings.TrimSpace(c.Query("sort_by"))
	if sortBy == "" {
		// 交接单里 /collection 的排序参数名是 sort（不是 sort_by），两个都认。
		sortBy = strings.TrimSpace(c.Query("sort"))
	}
	// sort_order：实现只认大写 ASC，其余一律 DESC；前端传 asc/desc 全小写 → 统一转大写。
	sortOrd := strings.ToUpper(strings.TrimSpace(c.DefaultQuery("sort_order", "desc")))
	if sortOrd != "ASC" {
		sortOrd = "DESC"
	}
	q := repository.CollectionListQuery{
		UserID:  c.Query("user_id"),
		Keyword: c.Query("keyword"),
		SortBy:  sortBy,
		SortOrd: sortOrd,
		Page:    page,
		Limit:   limit,
	}
	list, total, e := h.svc.List(c.Request.Context(), actorOf(c), q)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, page, limit)
}

// FindOne 合集详情 GET /collection/:id。
//
//	@Summary	合集详情
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "合集 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionDetailDto}
//	@Router		/collection/{id} [get]
//	@ID			CollectionController_findOne
func (h *CollectionHandler) FindOne(c *gin.Context) {
	view, e := h.svc.FindOne(c.Request.Context(), c.Param("id"), actorOf(c))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// Update 更新合集 PATCH /collection/:id。
//
//	@Summary	更新合集
//	@Tags		合集
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "合集 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		body body dto.UpdateCollectionRequest true "要改的字段（不传 = 不改）"
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionDto}
//	@Router		/collection/{id} [patch]
//	@ID			CollectionController_update
func (h *CollectionHandler) Update(c *gin.Context) {
	var req service.UpdateCollectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		ctFail(c, errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, err.Error()))
		return
	}
	view, e := h.svc.Update(c.Request.Context(), c.Param("id"), actorOf(c), req)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// Remove 删除合集 DELETE /collection/:id。
//
//	@Summary	删除合集
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "合集 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.DeleteResultDto}
//	@Router		/collection/{id} [delete]
//	@ID			CollectionController_remove
func (h *CollectionHandler) Remove(c *gin.Context) {
	out, e := h.svc.Remove(c.Request.Context(), c.Param("id"), actorOf(c))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// AddArticle 添加文章到合集 POST /collection/:id/article/:articleId。
//
//	@Summary	添加文章到合集
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "合集 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		article_id path string true "文章 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionArticleAddResultDto}
//	@Router		/collection/{id}/article/{article_id} [post]
//	@ID			CollectionController_addArticle
func (h *CollectionHandler) AddArticle(c *gin.Context) {
	out, e := h.svc.AddArticle(c.Request.Context(), c.Param("id"), c.Param("article_id"), actorOf(c), nil)
	if e != nil {
		ctFail(c, e)
		return
	}
	// message 提到顶层（原实现在 data 里带 message）；data 只留业务字段
	msg := i18n.CollectionArticleAdded
	if out != nil && !out.Added {
		msg = i18n.CollectionArticleExists
	}
	response.SuccessMsg(c, msg, out)
}

// RemoveArticle 从合集移除文章 DELETE /collection/:id/article/:articleId。
//
//	@Summary	从合集移除文章
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "合集 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		article_id path string true "文章 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionArticleRemoveResultDto}
//	@Router		/collection/{id}/article/{article_id} [delete]
//	@ID			CollectionController_removeArticle
func (h *CollectionHandler) RemoveArticle(c *gin.Context) {
	out, e := h.svc.RemoveArticle(c.Request.Context(), c.Param("id"), c.Param("article_id"), actorOf(c))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// ListItems 合集内文章列表 GET /collection/:id/items。
//
//	@Summary	合集内文章列表
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "合集 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		page query integer false "页码" example(1)
//	@Param		limit query integer false "每页条数" example(10)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.CollectionItemDto}}
//	@Router		/collection/{id}/items [get]
//	@ID			CollectionController_findItems
func (h *CollectionHandler) ListItems(c *gin.Context) {
	page, limit := pageOf(c)
	list, total, e := h.svc.ListItems(c.Request.Context(), c.Param("id"), actorOf(c), page, limit)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, page, limit)
}

// ReorderItems 合集内文章重排 PUT /collection/:id/items/order。
//
//	@Summary	调整合集内文章顺序
//	@Tags		合集
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "id" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		body body dto.ReorderCollectionItemsRequest true "articleIds 的顺序即展示顺序"
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionReorderResultDto}
//	@Router		/collection/{id}/items/order [put]
//	@ID			CollectionController_reorderItems
func (h *CollectionHandler) ReorderItems(c *gin.Context) {
	var req service.ReorderCollectionItemsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		ctFail(c, errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, err.Error()))
		return
	}
	out, e := h.svc.ReorderItems(c.Request.Context(), c.Param("id"), actorOf(c), req.ArticleIDs)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// CheckArticle 检查文章是否在合集中 GET /collection/check/:articleId。
//
//	@Summary	文章所在合集检查
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		article_id path string true "articleId" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.CollectionCheckDto}
//	@Router		/collection/check/{article_id} [get]
//	@ID			CollectionController_checkArticle
func (h *CollectionHandler) CheckArticle(c *gin.Context) {
	out, e := h.svc.CheckArticle(c.Request.Context(), actorOf(c), c.Param("article_id"))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// ArticleCollectionInfo 文章所在合集信息 GET /collection/article/:articleId/info。
//
//	@Summary	文章合集信息
//	@Tags		合集
//	@Produce	json
//	@Security	BearerAuth
//	@Param		article_id path string true "articleId" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.ArticleCollectionInfoDto}
//	@Router		/collection/article/{article_id}/info [get]
//	@ID			CollectionController_articleCollectionInfo
func (h *CollectionHandler) ArticleCollectionInfo(c *gin.Context) {
	out, e := h.svc.ArticleCollectionInfo(c.Request.Context(), actorOf(c), c.Param("article_id"))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// 让 dto 包成为本文件的真实 import：swag 按「注解所在文件的 import」解析跨包类型
// （docs/18 §三之一 约束 B），本文件的注解写了 dto.Xxx，这里必须引用一次。
// 不参与运行逻辑。
var _ = dto.ResponseBody{}
