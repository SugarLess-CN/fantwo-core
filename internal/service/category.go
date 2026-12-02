package service

import (
	"context"
	"errors"
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// ---------- 分类 DTO ----------

// CreateCategoryRequest 创建分类。
type CreateCategoryRequest struct {
	Name        string  `json:"name" binding:"required,max=50"`
	Description *string `json:"description" binding:"omitempty,max=200"`
	Sort        *int    `json:"sort"`
	ParentID    *string `json:"parent_id"`
	Link        *string `json:"link" binding:"omitempty,max=200"`
	Avatar      *string `json:"avatar"`
	Background  *string `json:"background"`
	Cover       *string `json:"cover"`
	Status      string  `json:"status" binding:"omitempty,oneof=ENABLED DISABLED"`
}

// UpdateCategoryRequest 更新分类（全字段可选）。
type UpdateCategoryRequest struct {
	Name        *string `json:"name" binding:"omitempty,max=50"`
	Description *string `json:"description" binding:"omitempty,max=200"`
	Sort        *int    `json:"sort"`
	ParentID    *string `json:"parent_id"`
	Link        *string `json:"link" binding:"omitempty,max=200"`
	Avatar      *string `json:"avatar"`
	Background  *string `json:"background"`
	Cover       *string `json:"cover"`
	Status      string  `json:"status" binding:"omitempty,oneof=ENABLED DISABLED"`
}

// CategoryView 分类视图（Tree 版本携带子分类）。
// CategoryView 分类对外视图。
//
// 空值规则见 docs/21-JSON序列化规范.md：
//   - 字符串：值类型，空时 ""（ParentID 曾是指针且无 omitempty → 响应里出现 null）
//   - 数组：Children 非 nil，空时 []（不再用 omitempty 省略）
//   - 时间：CreatedAt/UpdatedAt 必填，值类型不变
//
// CategoryView 分类视图 —— **dto.CategoryDto 的别名**（2026-12-02 收敛契约漂移）。
//
// 此前是独立结构体：swagger 声明 dto.CategoryDto、运行时抛 CategoryView，
// 两份定义各自演进 —— 加缩略图字段时就会「文档有、实现没有」。
// 改成别名后物理同一份，字段只维护 dto 一处。
type CategoryView = dto.CategoryDto

// CategoryService 分类业务逻辑（对齐原 NestJS CategoryService）。
type CategoryService struct {
	repo *repository.CategoryRepository
	log  *zap.Logger
}

// NewCategoryService 构造分类服务。
func NewCategoryService(repo *repository.CategoryRepository, log *zap.Logger) *CategoryService {
	if log == nil {
		log = zap.NewNop()
	}
	return &CategoryService{repo: repo, log: log}
}

// ErrCategoryNotFound 分类不存在。
var ErrCategoryNotFound = errcode.ErrNotFound.WithKey(i18n.CategoryNotFound)

// Create 创建分类（名称唯一，父分类需存在）。
func (s *CategoryService) Create(ctx context.Context, req CreateCategoryRequest) (*CategoryView, *errcode.Err) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errcode.ErrBadRequest.WithKey(i18n.CategoryNameRequired)
	}
	if _, err := s.repo.FindByName(ctx, name); err == nil {
		return nil, errcode.ErrConflict.WithKeyf(i18n.CategoryNameExists, name)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		s.log.Error("查询分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}

	// 父分类校验
	if req.ParentID != nil && *req.ParentID != "" {
		if _, err := s.repo.FindByID(ctx, *req.ParentID); err != nil {
			return nil, errcode.ErrBadRequest.WithKey(i18n.CategoryParentMissing)
		}
	}

	status := req.Status
	if status == "" {
		status = model.CategoryStatusEnabled
	}
	c := &model.Category{
		Name:        name,
		Description: req.Description,
		ParentID:    req.ParentID,
		Link:        req.Link,
		Avatar:      req.Avatar,
		Background:  req.Background,
		Cover:       req.Cover,
		Sort:        intVal(req.Sort),
		Status:      status,
	}
	if c.ParentID != nil && *c.ParentID == "" {
		c.ParentID = nil
	}
	if err := s.repo.Create(ctx, c); err != nil {
		s.log.Error("创建分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	v := toCategoryView(*c)
	one := []CategoryView{v}
	s.attachCategoryThumbnails(ctx, one)
	return &one[0], nil
}

// List 分类列表（对齐 GET /category）。

// attachCategoryThumbnails 批量填充分类头像/背景/封面的缩略图（含 children）。
//
// 与文章/评论同一口径：一次 Batch 覆盖整页，不做逐条查询。
func (s *CategoryService) attachCategoryThumbnails(ctx context.Context, views []CategoryView) {
	r := resolverOr(nil)
	if r == nil || len(views) == 0 {
		return
	}
	urls := make([]string, 0, len(views)*3)
	collect := func(v *CategoryView) {
		if v.Avatar != "" {
			urls = append(urls, v.Avatar)
		}
		if v.Background != "" {
			urls = append(urls, v.Background)
		}
		if v.Cover != "" {
			urls = append(urls, v.Cover)
		}
	}
	for i := range views {
		collect(&views[i])
		for j := range views[i].Children {
			collect(&views[i].Children[j])
		}
	}
	if len(urls) == 0 {
		return
	}
	m := r.Batch(ctx, urls)
	setPtr := func(url string, dst **dto.ThumbnailsDto) {
		if url == "" {
			return
		}
		if th, ok := m[stripToRelPath(url)]; ok && !th.IsEmpty() {
			t := th
			*dst = &t
		}
	}
	fill := func(v *CategoryView) {
		setPtr(v.Avatar, &v.AvatarThumbnails)
		setPtr(v.Background, &v.BackgroundThumbnails)
		setPtr(v.Cover, &v.CoverThumbnails)
	}
	for i := range views {
		fill(&views[i])
		for j := range views[i].Children {
			fill(&views[i].Children[j])
		}
	}
}

// withTree=true 时返回两级树（父分类的 children 内嵌子分类）。
func (s *CategoryService) List(ctx context.Context, q repository.CategoryListQuery, withTree bool) ([]CategoryView, int64, *errcode.Err) {
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	if q.Limit > 100 {
		q.Limit = 100
	}

	if withTree {
		all, err := s.repo.All(ctx)
		if err != nil {
			s.log.Error("查询分类树失败", zap.Error(err))
			return nil, 0, errcode.ErrInternal
		}
		tree := buildCategoryTree(all)
		s.attachCategoryThumbnails(ctx, tree)
		return tree, int64(len(all)), nil
	}

	// 默认行为对齐原仓库 category.service.ts findAll：
	// 不传 parent_id 时**只查根分类**（parent_id IS NULL），并 leftJoinAndSelect children
	// 把子分类内嵌到父分类的 children 里；传了 parent_id 才查那个父分类的子分类。
	// （2026-12-01 修复：原实现返回平铺全部、children 恒为空，与原仓库不一致）
	if q.ParentID == "" {
		q.OnlyRoot = true
	}

	rows, total, err := s.repo.List(ctx, q)
	if err != nil {
		s.log.Error("查询分类列表失败", zap.Error(err))
		return nil, 0, errcode.ErrInternal
	}
	out := make([]CategoryView, 0, len(rows))
	for _, r := range rows {
		v := toCategoryView(r)
		// 只查根分类时，把直接子分类填进 children（原仓库 leftJoinAndSelect children）
		if q.OnlyRoot {
			if children, err := s.repo.Children(ctx, r.ID); err == nil && len(children) > 0 {
				v.Children = make([]CategoryView, 0, len(children))
				for _, ch := range children {
					v.Children = append(v.Children, toCategoryView(ch))
				}
			}
		}
		out = append(out, v)
	}
	s.attachCategoryThumbnails(ctx, out)
	return out, total, nil
}

// FindOne 分类详情（对齐 GET /category/:id），附带直接子分类。
func (s *CategoryService) FindOne(ctx context.Context, id string) (*CategoryView, *errcode.Err) {
	c, err := s.repo.FindByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCategoryNotFound
		}
		s.log.Error("查询分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	v := toCategoryView(*c)
	if children, err := s.repo.Children(ctx, id); err == nil && len(children) > 0 {
		for _, ch := range children {
			v.Children = append(v.Children, toCategoryView(ch))
		}
	}
	return &v, nil
}

// Update 更新分类。
func (s *CategoryService) Update(ctx context.Context, id string, req UpdateCategoryRequest) (*CategoryView, *errcode.Err) {
	if _, err := s.repo.FindByID(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCategoryNotFound
		}
		s.log.Error("查询分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}

	fields := map[string]interface{}{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, errcode.ErrBadRequest.WithKey(i18n.CategoryNameRequired)
		}
		if other, err := s.repo.FindByName(ctx, name); err == nil && other.ID != id {
			return nil, errcode.ErrConflict.WithKeyf(i18n.CategoryNameExists, name)
		}
		fields["name"] = name
	}
	if req.Description != nil {
		fields["description"] = *req.Description
	}
	if req.Sort != nil {
		fields["sort"] = *req.Sort
	}
	if req.Link != nil {
		fields["link"] = *req.Link
	}
	if req.Avatar != nil {
		fields["avatar"] = *req.Avatar
	}
	if req.Background != nil {
		fields["background"] = *req.Background
	}
	if req.Cover != nil {
		fields["cover"] = *req.Cover
	}
	if req.Status != "" {
		fields["status"] = req.Status
	}
	if req.ParentID != nil {
		parentID := *req.ParentID
		if parentID == "" {
			fields["parent_id"] = nil
		} else {
			if parentID == id {
				return nil, errcode.ErrBadRequest.WithKey(i18n.CategoryParentSelf)
			}
			if _, err := s.repo.FindByID(ctx, parentID); err != nil {
				return nil, errcode.ErrBadRequest.WithKey(i18n.CategoryParentMissing)
			}
			fields["parent_id"] = parentID
		}
	}

	if err := s.repo.UpdateFields(ctx, id, fields); err != nil {
		s.log.Error("更新分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	c, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	v := toCategoryView(*c)
	return &v, nil
}

// Remove 删除分类；存在子分类时拒绝删除（防止树断裂）。
func (s *CategoryService) Remove(ctx context.Context, id string) (*dto.DeleteResultDto, *errcode.Err) {
	if _, err := s.repo.FindByID(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCategoryNotFound
		}
		return nil, errcode.ErrInternal
	}
	has, err := s.repo.HasChildren(ctx, id)
	if err != nil {
		s.log.Error("查询子分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	if has {
		return nil, errcode.ErrBadRequest.WithKey(i18n.CategoryHasChildren)
	}
	if err := s.repo.SoftDelete(ctx, id); err != nil {
		s.log.Error("删除分类失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	return &dto.DeleteResultDto{ID: id, Deleted: true}, nil
}

// toCategoryView 实体转视图。
func toCategoryView(c model.Category) CategoryView {
	return CategoryView{
		ID:           c.ID,
		Name:         c.Name,
		Description:  strOrEmpty(c.Description),
		ParentID:     strOrEmpty(c.ParentID),
		Link:         strOrEmpty(c.Link),
		Avatar:       normalizeUploadURL(nil, strOrEmpty(c.Avatar)),
		Background:   normalizeUploadURL(nil, strOrEmpty(c.Background)),
		Cover:        normalizeUploadURL(nil, strOrEmpty(c.Cover)),
		Sort:         c.Sort,
		Status:       c.Status,
		ArticleCount: c.ArticleCount,
		FollowCount:  c.FollowCount,
		CreatedAt:    c.CreatedAt,
		UpdatedAt:    c.UpdatedAt,
		// 在这里兜底而不是在每个调用点：toCategoryView 是**唯一**的组装入口，
		// 放在这能保证 tree / list / findOne 三条路径的 children 都是 [] 而非 null。
		Children: make([]CategoryView, 0),
	}
}

// buildCategoryTree 构建两级分类树。
func buildCategoryTree(all []model.Category) []CategoryView {
	byParent := map[string][]model.Category{}
	roots := make([]model.Category, 0, len(all))
	for _, c := range all {
		if c.ParentID == nil || *c.ParentID == "" {
			roots = append(roots, c)
			continue
		}
		byParent[*c.ParentID] = append(byParent[*c.ParentID], c)
	}
	out := make([]CategoryView, 0, len(roots))
	for _, r := range roots {
		v := toCategoryView(r)
		// 显式初始化为空切片：叶节点没有子分类时，nil 会序列化成 null，
		// 而规范要求 []（docs/21-JSON序列化规范.md）
		v.Children = make([]CategoryView, 0, len(byParent[r.ID]))
		for _, ch := range byParent[r.ID] {
			v.Children = append(v.Children, toCategoryView(ch))
		}
		out = append(out, v)
	}
	return out
}
