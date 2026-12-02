package handler

import (
	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// CategoryHandler 分类管理 HTTP 处理（对齐原 CategoryController）。
type CategoryHandler struct {
	svc *service.CategoryService
	log *zap.Logger
}

// parseCategoryQuery 解析分类列表 query。
func parseCategoryQuery(c *gin.Context) repository.CategoryListQuery {
	page, limit := pageOf(c)
	q := repository.CategoryListQuery{
		Name:     c.Query("name"),
		Status:   c.Query("status"),
		ParentID: c.Query("parent_id"),
		SortBy:   c.Query("sort_by"),
		SortOrd:  c.DefaultQuery("sort_order", "DESC"),
		Page:     page,
		Limit:    limit,
	}
	// parentId=0 视为「只取根分类」（对齐原 DTO 把 0 转 null 的语义）
	if c.Query("parent_id") == "0" {
		q.ParentID = ""
		q.OnlyRoot = true
	}
	return q
}

// Create 创建分类 POST /category（权限 category:create）。
//
//	@Summary	创建分类
//	@Tags		分类
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		body body dto.CreateCategoryRequest true "分类创建入参（name 必填；parent_id 为空=一级分类）"
//	@Success	200	{object}	dto.ResponseBody{data=dto.CategoryDto}
//	@ID			CategoryController_create
//	@Router		/category [post]
func (h *CategoryHandler) Create(c *gin.Context) {
	var req service.CreateCategoryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		ctFail(c, errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, err.Error()))
		return
	}
	view, e := h.svc.Create(c.Request.Context(), req)
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// List 分类列表 GET /category（可选登录；tree=true 返回两级树）。
//
//	@Summary	分类列表（名称搜索 + 多维过滤；默认只返回根分类，子分类内嵌 children）
//	@Tags		分类
//	@Produce	json
//	@Param		name query string false "分类名关键字（**模糊搜索**，大小写不敏感 ILIKE %name%）" example(风景)
//	@Param		status query string false "状态过滤" enums(ENABLED, DISABLED) example(ENABLED)
//	@Param		parent_id query string false "父分类 ID（精确匹配，查它的子分类）。**不传 = 只返回根分类**，子分类内嵌在 children 里；传 `0` 等价于不传" example(2b3c4d5e-0000-4f60-9bac-000000000002)
//	@Param		sort_by query string false "排序字段（**大小写敏感，取值为 camelCase**；不传或传其它值 → 按 sort 列）" enums(sort, articleCount, followCount, latest, createdAt) example(sort)
//	@Param		sort_order query string false "排序方向。**只认 ASC，其余（含 desc）一律按 DESC 处理**" enums(ASC, DESC) example(DESC) default(DESC)
//	@Param		tree query string false "是否返回完整分类树（true/1/yes/on 生效）。⚠️ **tree=true 时 name / status / parent_id / sort_by / sort_order / page / limit 全部被忽略**，恒返回全量树" enums(true, false) example(false)
//	@Param		page query integer false "页码，最小 1" example(1) default(1)
//	@Param		limit query integer false "每页条数" example(10) default(10)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.CategoryDto}}
//	@ID			CategoryController_findAll
//	@Router		/category [get]
func (h *CategoryHandler) List(c *gin.Context) {
	q := parseCategoryQuery(c)
	list, total, e := h.svc.List(c.Request.Context(), q, boolQuery(c, "tree"))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctPage(c, list, total, q.Page, q.Limit)
}

// FindOne 分类详情 GET /category/:id。
//
//	@Summary	分类详情
//	@Tags		分类
//	@Produce	json
//	@Param		id path string true "分类 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.CategoryDto}
//	@ID			CategoryController_findOne
//	@Router		/category/{id} [get]
func (h *CategoryHandler) FindOne(c *gin.Context) {
	view, e := h.svc.FindOne(c.Request.Context(), c.Param("id"))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, view)
}

// Update 更新分类 PATCH /category/:id（权限 category:update）。
//
//	@Summary	更新分类
//	@Tags		分类
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "分类 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Param		body body dto.UpdateCategoryRequest true "分类更新入参（字段可选，传哪个改哪个）"
//	@Success	200	{object}	dto.ResponseBody{data=dto.CategoryDto}
//	@ID			CategoryController_update
//	@Router		/category/{id} [patch]
func (h *CategoryHandler) Update(c *gin.Context) {
	var req service.UpdateCategoryRequest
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

// Remove 删除分类 DELETE /category/:id（权限 category:delete）。
//
//	@Summary	删除分类
//	@Tags		分类
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "分类 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.DeleteResultDto}
//	@ID			CategoryController_remove
//	@Router		/category/{id} [delete]
func (h *CategoryHandler) Remove(c *gin.Context) {
	out, e := h.svc.Remove(c.Request.Context(), c.Param("id"))
	if e != nil {
		ctFail(c, e)
		return
	}
	ctOK(c, out)
}

// 让 dto 包成为真实 import（swag 只按注解所在文件的 import 解析跨包类型）。
var _ = dto.ResponseBody{}
