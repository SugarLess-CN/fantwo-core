package handler

import (
	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// TagHandler 标签管理 HTTP 处理（对齐原 TagController）。
type TagHandler struct {
	svc *service.TagService
	log *zap.Logger
}

// Create 创建标签 POST /tag（权限 tag:create）。
//
//	@Summary	创建标签
//	@Tags		标签
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagDto}
//	@ID			TagController_create
//	@Param		body body dto.CreateTagRequest true "请求体"
//	@Router		/tag [post]
func (h *TagHandler) Create(c *gin.Context) {
	var req service.CreateTagRequest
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

// List 标签列表 GET /tag（可选登录）。
//
//	@Summary	标签列表
//	@Tags		标签
//	@Produce	json
//	@Param		page query integer false "页码" example(1)
//	@Param		limit query integer false "每页条数" example(10)
//	@Param		keyword query string false "标签名关键字（推荐）" example(风景)
//	@Param		name query string false "标签名关键字（旧名，keyword 为空时兜底）" example(风景)
//	@Param		sort_by query string false "排序字段：sort=人工排序位(默认)、hot=文章数最多(等价 articleCount)、latest=最新、articleCount/followCount=计数字段" enums(sort, hot, latest, articleCount, followCount) example(latest)
//	@Param		sort_order query string false "排序方向，大小写不敏感，默认 desc" enums(asc, desc) example(desc)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.TagDto}}
//	@ID			TagController_findAll
//	@Router		/tag [get]
func (h *TagHandler) List(c *gin.Context) {
	q := parseTagQuery(c)
	list, total, e := h.svc.List(c.Request.Context(), actorOf(c), q)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, q.Page, q.Limit)
}

// Recommended 推荐标签 GET /tag/recommended（可选登录）。
//
//	@Summary	推荐标签
//	@Tags		标签
//	@Produce	json
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagDto}
//	@ID			TagController_getRecommendedTags
//	@Router		/tag/recommended [get]
func (h *TagHandler) Recommended(c *gin.Context) {
	page, limit := pageOf(c)
	list, total, e := h.svc.Recommended(c.Request.Context(), actorOf(c), page, limit)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, page, limit)
}

// Hot 热门标签统计 GET /tag/hot（可选登录）。
//
//	@Summary	热门标签
//	@Tags		标签
//	@Produce	json
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagDto}
//	@ID			TagController_getHotTags
//	@Router		/tag/hot [get]
func (h *TagHandler) Hot(c *gin.Context) {
	list, e := h.svc.Hot(c.Request.Context(), actorOf(c), intQuery(c, "limit", 10))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, list)
}

// FollowedList 用户关注标签 GET /tag/followed/list（可选登录）。
//
//	@Summary	我关注的标签
//	@Tags		标签
//	@Produce	json
//	@Security	BearerAuth
//	@Param		page query integer false "页码" example(1)
//	@Param		limit query integer false "每页条数" example(10)
//	@Param		user_id query string false "目标用户 ID（缺省看自己）" example(64b59ed4-1a2b-4c3d-8e9f-0123456789ab)
//	@Param		keyword query string false "标签名关键字（推荐）" example(风景)
//	@Param		name query string false "标签名关键字（旧名，keyword 为空时兜底）" example(风景)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.TagDto}}
//	@ID			TagController_getFollowedTags
//	@Router		/tag/followed/list [get]
func (h *TagHandler) FollowedList(c *gin.Context) {
	page, limit := pageOf(c)
	// keyword 优先、name 兜底（与 parseTagQuery 同口径，D8）
	name := c.Query("keyword")
	if name == "" {
		name = c.Query("name")
	}
	list, total, e := h.svc.FollowedList(c.Request.Context(), actorOf(c), c.Query("user_id"), name, page, limit)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, page, limit)
}

// FindOne 标签详情 GET /tag/:id（可选登录）。
//
//	@Summary	标签详情
//	@Tags		标签
//	@Produce	json
//	@Param		id path string true "标签 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagDto}
//	@ID			TagController_findOne
//	@Router		/tag/{id} [get]
func (h *TagHandler) FindOne(c *gin.Context) {
	view, e := h.svc.FindOne(c.Request.Context(), c.Param("id"), actorOf(c))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// Update 更新标签 PATCH /tag/:id（权限 tag:update）。
//
//	@Summary	更新标签
//	@Tags		标签
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "标签 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		body body dto.UpdateTagRequest true "tagRequest"
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagDto}
//	@ID			TagController_update
//	@Router		/tag/{id} [patch]
func (h *TagHandler) Update(c *gin.Context) {
	var req service.UpdateTagRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		ctFail(c, errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, err.Error()))
		return
	}
	view, e := h.svc.Update(c.Request.Context(), c.Param("id"), req)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// Remove 删除标签 DELETE /tag/:id（权限 tag:delete）。
//
//	@Summary	删除标签
//	@Tags		标签
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "标签 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.DeleteResultDto}
//	@ID			TagController_remove
//	@Router		/tag/{id} [delete]
func (h *TagHandler) Remove(c *gin.Context) {
	out, e := h.svc.Remove(c.Request.Context(), c.Param("id"))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// Follow 关注标签 POST /tag/:id/follow。
//
//	@Summary	关注标签
//	@Tags		标签
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "标签 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagFollowDto}
//	@ID			TagController_follow
//	@Router		/tag/{id}/follow [post]
func (h *TagHandler) Follow(c *gin.Context) {
	out, e := h.svc.Follow(c.Request.Context(), c.Param("id"), actorOf(c))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// Unfollow 取消关注标签 DELETE /tag/:id/follow。
//
//	@Summary	取消关注标签
//	@Tags		标签
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "id" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.TagFollowDto}
//	@ID			TagController_unfollow
//	@Router		/tag/{id}/follow [delete]
func (h *TagHandler) Unfollow(c *gin.Context) {
	out, e := h.svc.Unfollow(c.Request.Context(), c.Param("id"), actorOf(c))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// 让 dto 包成为真实 import（swag 只按注解所在文件的 import 解析跨包类型）。
var _ = dto.ResponseBody{}

// SearchTags GET /search/tags：标签搜索（公开端点，可选登录）。
//
//	@Summary	搜索标签
//	@Tags		搜索
//	@Produce	json
//	@Param		keyword query string false "标签名关键字" example(风景)
//	@Param		name query string false "标签名关键字（旧名，keyword 为空时兜底）" example(风景)
//	@Param		sort_by query string false "排序字段（与 /tag 同口径）" enums(sort, hot, latest, articleCount, followCount) example(latest)
//	@Param		sort_order query string false "排序方向，大小写不敏感" enums(asc, desc) example(desc) default(desc)
//	@Param		page query integer false "页码，最小 1" example(1) default(1)
//	@Param		limit query integer false "每页条数，范围 1~100" example(10) default(10)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.TagDto}}
//	@ID			SearchController_searchTags
//	@Router		/search/tags [get]
//
// 与 GET /tag 共用 parseTagQuery（keyword 优先、name 兜底）与 TagService.List，
// **零重复实现** —— 独立方法只是为了给 swag 一个不同路径的锚点。
func (h *TagHandler) SearchTags(c *gin.Context) {
	q := parseTagQuery(c)
	list, total, e := h.svc.List(c.Request.Context(), actorOf(c), q)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, q.Page, q.Limit)
}
