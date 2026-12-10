package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// ---------- 合集 DTO ----------
//
// 结构与 json tag 的唯一定义源在 internal/dto/collection.go（swag schema 名 = dto.Xxx）。
// 这里一律用**类型别名**而不是重复声明字段：
// 重复声明就会「改了一处忘了另一处」，文档与运行时悄悄漂移 —— 这是 docs/18 要防的事。
//
// 请求体同名同形地别名到 dto：gin 的 binding tag 跟着类型走，dto 里已带全。

// CreateCollectionRequest 创建合集（dto.CreateCollectionRequest 的别名）。
type CreateCollectionRequest = dto.CreateCollectionRequest

// UpdateCollectionRequest 更新合集（全字段可选，dto.UpdateCollectionRequest 的别名）。
type UpdateCollectionRequest = dto.UpdateCollectionRequest

// ReorderCollectionItemsRequest 合集内文章重排（dto.ReorderCollectionItemsRequest 的别名）。
type ReorderCollectionItemsRequest = dto.ReorderCollectionItemsRequest

// CollectionView 合集基础视图（dto.CollectionDto 的别名）。
//
// 字符串字段在 dto 里是值类型（空时 ""），组装见 toCollectionView 的 strOrEmpty。
type CollectionView = dto.CollectionDto

// CollectionDetailView 合集详情视图（dto.CollectionDetailDto 的别名）。
//
// 与 CollectionView 的差别只有 items：详情的 items 无 omitempty，空时必须是 []。
type CollectionDetailView = dto.CollectionDetailDto

// CollectionItemView 合集条目视图（dto.CollectionItemDto 的别名）。
type CollectionItemView = dto.CollectionItemDto

// reorderSortValue 合集重排后的排序值：传入顺序即展示顺序，越靠前越大。
//
// 防的 bug：合集「拖拽排序」后顺序反了 / 首个元素被挤到末尾。
// 例：3 个元素，idx=0 → 3（最前），idx=2 → 1（最后）。
func reorderSortValue(total, idx int) int {
	return total - idx
}

// CollectionService 合集业务逻辑（对齐原 NestJS CollectionService）。
type CollectionService struct {
	repo *repository.CollectionRepository
	arts *repository.ArticleRepository
	log  *zap.Logger
	// artSvc 完整的文章服务（2026-12-04 F-017）：合集条目要内嵌文章视图，
	// 必须复用装配好的 ArticleService —— 它带 tags/cats/authors/thumbs/cfg。
	//
	// 为什么不能手工造：原实现在 buildArticleViewsFor 里 `&ArticleService{repo, log}`
	// 只赋两个字段，而 BuildViews 还要用 s.tags / s.cats（当时无判空）
	// → nil receiver panic → GET /collection/{id}/items 恒 500。
	// nil 时回落到「只带 repo/log」的旧路径（BuildViews 已加判空，不会再崩）。
	artSvc *ArticleService
}

// NewCollectionService 构造合集服务。
func NewCollectionService(
	repo *repository.CollectionRepository,
	arts *repository.ArticleRepository,
	log *zap.Logger,
) *CollectionService {
	if log == nil {
		log = zap.NewNop()
	}
	return &CollectionService{repo: repo, arts: arts, log: log}
}

// SetArticleService 注入完整文章服务（装配期调用），供合集条目内嵌文章视图复用。
func (s *CollectionService) SetArticleService(a *ArticleService) { s.artSvc = a }

// ErrCollectionNotFound 合集不存在。
var ErrCollectionNotFound = errcode.ErrNotFound.WithKey(i18n.CollectionNotFound)

// getCollection 取合集并校验归属（ownerOnly 时要求本人）。
func (s *CollectionService) getCollection(ctx context.Context, id string, actor Actor, ownerOnly bool) (*model.Collection, *errcode.Err) {
	c, err := s.repo.FindByID(ctx, id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCollectionNotFound
		}
		s.log.Error("查询合集失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	if ownerOnly && c.UserID != actor.UserID {
		return nil, errcode.ErrForbidden.WithKey(i18n.CollectionNoPermission)
	}
	// 私有合集：非本人不可见
	if !ownerOnly && !c.IsPublic && c.UserID != actor.UserID {
		return nil, errcode.ErrForbidden.WithKey(i18n.CollectionPrivate)
	}
	return c, nil
}

// Create 创建合集（对齐 POST /collection）。
func (s *CollectionService) Create(ctx context.Context, actor Actor, req CreateCollectionRequest) (*CollectionView, *errcode.Err) {
	if actor.Anonymous() {
		return nil, errcode.ErrUnauthorized
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errcode.ErrBadRequest.WithKey(i18n.CollectionNameRequired)
	}
	c := &model.Collection{
		Name:        name,
		Description: req.Description,
		Avatar:      req.Avatar,
		Cover:       req.Cover,
		IsPublic:    boolVal(req.IsPublic),
		Sort:        intVal(req.Sort),
		UserID:      actor.UserID,
	}
	if err := s.repo.Create(ctx, c); err != nil {
		s.log.Error("创建合集失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	v := toCollectionView(*c)
	return &v, nil
}

// List 合集列表（对齐 GET /collection）。

// attachCollectionImages 批量填充合集头像/封面的缩略图尺寸（2026-12-02）。
func (s *CollectionService) attachCollectionImages(ctx context.Context, views []CollectionView) {
	r := imageResolverOr(nil)
	if r == nil || len(views) == 0 {
		return
	}
	urls := make([]string, 0, len(views)*2)
	for i := range views {
		if views[i].Avatar.Origin != "" {
			urls = append(urls, views[i].Avatar.Origin)
		}
		if views[i].Cover.Origin != "" {
			urls = append(urls, views[i].Cover.Origin)
		}
	}
	if len(urls) == 0 {
		return
	}
	m := r.Batch(ctx, urls)
	for i := range views {
		if views[i].Avatar.Origin != "" {
			views[i].Avatar = m[stripToRelPath(views[i].Avatar.Origin)]
		}
		if views[i].Cover.Origin != "" {
			views[i].Cover = m[stripToRelPath(views[i].Cover.Origin)]
		}
	}
}

func (s *CollectionService) List(ctx context.Context, actor Actor, q repository.CollectionListQuery) ([]CollectionView, int64, *errcode.Err) {
	if actor.Anonymous() {
		return nil, 0, errcode.ErrUnauthorized
	}
	if q.Page <= 0 {
		q.Page = 1
	}
	if q.Limit <= 0 {
		q.Limit = 10
	}
	if q.Limit > 100 {
		q.Limit = 100
	}
	rows, total, err := s.repo.List(ctx, q)
	if err != nil {
		s.log.Error("查询合集列表失败", zap.Error(err))
		return nil, 0, errcode.ErrInternal
	}
	out := make([]CollectionView, 0, len(rows))
	for _, r := range rows {
		// 私有合集仅本人可见
		if !r.IsPublic && r.UserID != actor.UserID {
			total--
			continue
		}
		out = append(out, toCollectionView(r))
	}
	if total < 0 {
		total = 0
	}
	s.attachCollectionImages(ctx, out)
	return out, total, nil
}

// FindOne 合集详情（对齐 GET /collection/:id），附带条目与文章概要。
func (s *CollectionService) FindOne(ctx context.Context, id string, actor Actor) (*CollectionDetailView, *errcode.Err) {
	c, e := s.getCollection(ctx, id, actor, false)
	if e != nil {
		return nil, e
	}
	// 访问量自增（失败不影响主流程）
	if err := s.repo.IncrCounter(ctx, id, "views", 1); err != nil {
		s.log.Warn("合集访问量自增失败", zap.Error(err))
	} else {
		c.Views++
	}

	// Items 预置空切片：详情契约要求无条目时是 [] 而不是 null（docs/21 §一），
	// 也不能因为下面 AllItems 出错就退化成 null。
	v := CollectionDetailView{
		CollectionDto: toCollectionView(*c),
		Items:         make([]CollectionItemView, 0),
	}
	items, err := s.repo.AllItems(ctx, id)
	if err != nil {
		s.log.Warn("查询合集条目失败", zap.Error(err))
		return &v, nil
	}
	v.Items = s.buildItemViews(ctx, items, actor)
	return &v, nil
}

// Update 更新合集（仅本人）。
func (s *CollectionService) Update(ctx context.Context, id string, actor Actor, req UpdateCollectionRequest) (*CollectionView, *errcode.Err) {
	if actor.Anonymous() {
		return nil, errcode.ErrUnauthorized
	}
	if _, e := s.getCollection(ctx, id, actor, true); e != nil {
		return nil, e
	}

	fields := map[string]interface{}{}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			return nil, errcode.ErrBadRequest.WithKey(i18n.CollectionNameRequired)
		}
		fields["name"] = name
	}
	if req.Description != nil {
		fields["description"] = *req.Description
	}
	if req.Avatar != nil {
		fields["avatar"] = *req.Avatar
	}
	if req.Cover != nil {
		fields["cover"] = *req.Cover
	}
	if req.IsPublic != nil {
		fields["is_public"] = *req.IsPublic
	}
	if req.Sort != nil {
		fields["sort"] = *req.Sort
	}
	if err := s.repo.UpdateFields(ctx, id, fields); err != nil {
		s.log.Error("更新合集失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	c, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	v := toCollectionView(*c)
	return &v, nil
}

// Remove 删除合集并清空条目（仅本人）。
//
// 返回具名结构（dto.DeleteResultDto）而不是 map：手写 map 的键没有任何约束，
// 改一个键名不会有任何编译错误，文档就会静默失真（docs/18 §一 的教训）。
func (s *CollectionService) Remove(ctx context.Context, id string, actor Actor) (*dto.DeleteResultDto, *errcode.Err) {
	if actor.Anonymous() {
		return nil, errcode.ErrUnauthorized
	}
	if _, e := s.getCollection(ctx, id, actor, true); e != nil {
		return nil, e
	}
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := s.repo.WithTx(tx)
		if err := repo.DeleteItemsByCollection(ctx, id); err != nil {
			return err
		}
		return repo.SoftDelete(ctx, id)
	})
	if err != nil {
		s.log.Error("删除合集失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	out := dto.DeleteResultDto{ID: id, Deleted: true}
	return &out, nil
}

// AddArticle 添加文章到合集（对齐 POST /collection/:id/article/:articleId）。
// 重复添加幂等返回（不报错，保留原排序）。
func (s *CollectionService) AddArticle(ctx context.Context, id, articleID string, actor Actor, note *string) (*dto.CollectionArticleAddResultDto, *errcode.Err) {
	if actor.Anonymous() {
		return nil, errcode.ErrUnauthorized
	}
	if _, e := s.getCollection(ctx, id, actor, true); e != nil {
		return nil, e
	}
	// 文章存在性
	if _, err := s.arts.FindByID(ctx, articleID); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrNotFound.WithKey(i18n.ArticleNotFound)
		}
		s.log.Error("查询文章失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	if _, err := s.repo.FindItem(ctx, id, articleID); err == nil {
		// message 提到顶层：handler 按 added=false 用 SuccessMsg 提示已存在。
		// 不带 sort —— 没有新排序值可给（dto 里 Sort 是 *int + omitempty）。
		out := dto.CollectionArticleAddResultDto{Added: false}
		return &out, nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		s.log.Error("查询合集条目失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}

	sort, err := s.repo.NextItemSort(ctx, id)
	if err != nil {
		s.log.Error("计算合集排序失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	err = s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := s.repo.WithTx(tx)
		if err := repo.CreateItem(ctx, &model.CollectionItem{
			CollectionID: id,
			ArticleID:    articleID,
			UserID:       actor.UserID,
			Sort:         sort,
			Note:         note,
		}); err != nil {
			return err
		}
		return repo.IncrCounter(ctx, id, "item_count", 1)
	})
	if err != nil {
		s.log.Error("添加合集条目失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	out := dto.CollectionArticleAddResultDto{Added: true, Sort: &sort}
	return &out, nil
}

// RemoveArticle 从合集移除文章（对齐 DELETE /collection/:id/article/:articleId）。
func (s *CollectionService) RemoveArticle(ctx context.Context, id, articleID string, actor Actor) (*dto.CollectionArticleRemoveResultDto, *errcode.Err) {
	if actor.Anonymous() {
		return nil, errcode.ErrUnauthorized
	}
	if _, e := s.getCollection(ctx, id, actor, true); e != nil {
		return nil, e
	}
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := s.repo.WithTx(tx)
		if err := repo.DeleteItem(ctx, id, articleID); err != nil {
			return err
		}
		return repo.IncrCounter(ctx, id, "item_count", -1)
	})
	if err != nil {
		s.log.Error("移除合集条目失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	out := dto.CollectionArticleRemoveResultDto{Removed: true}
	return &out, nil
}

// ReorderItems 合集内文章重排（按下标顺序写入 sort，越大越靠前）。
func (s *CollectionService) ReorderItems(ctx context.Context, id string, actor Actor, articleIDs []string) (*dto.CollectionReorderResultDto, *errcode.Err) {
	if actor.Anonymous() {
		return nil, errcode.ErrUnauthorized
	}
	if _, e := s.getCollection(ctx, id, actor, true); e != nil {
		return nil, e
	}
	total := len(articleIDs)
	err := s.repo.DB().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := s.repo.WithTx(tx)
		for idx, articleID := range articleIDs {
			it, err := repo.FindItem(ctx, id, articleID)
			if err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue // 不在合集内则跳过，保持整体幂等
				}
				return err
			}
			// 传入顺序即展示顺序：越靠前 sort 越大
			if err := repo.UpdateItemFields(ctx, it.ID, map[string]interface{}{"sort": reorderSortValue(total, idx)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		s.log.Error("合集重排失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	out := dto.CollectionReorderResultDto{Reordered: len(articleIDs)}
	return &out, nil
}

// ListItems 合集内文章列表（对齐 GET /collection/:id/items）。
func (s *CollectionService) ListItems(ctx context.Context, id string, actor Actor, page, limit int) ([]CollectionItemView, int64, *errcode.Err) {
	if actor.Anonymous() {
		return nil, 0, errcode.ErrUnauthorized
	}
	if _, e := s.getCollection(ctx, id, actor, false); e != nil {
		return nil, 0, e
	}
	if page <= 0 {
		page = 1
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 100 {
		limit = 100
	}
	items, total, err := s.repo.ListItems(ctx, id, page, limit)
	if err != nil {
		s.log.Error("查询合集条目失败", zap.Error(err))
		return nil, 0, errcode.ErrInternal
	}
	return s.buildItemViews(ctx, items, actor), total, nil
}

// CheckArticle 检查文章是否被**作者**放进了合集（GET /collection/check/:articleId）。
//
// **未登录可用**（F-022，2026-12-10）：合集是作者对作品的编排，不是浏览者的收藏 ——
// 答案与访客是谁无关，游客同样该看得到「这篇文章属于哪个合集」。
func (s *CollectionService) CheckArticle(ctx context.Context, actor Actor, articleID string) (*dto.CollectionCheckDto, *errcode.Err) {
	authorID, e := s.authorOfArticle(ctx, articleID)
	if e != nil {
		return nil, e
	}
	collections, err := s.repo.AuthorCollectionsContaining(ctx, authorID, articleID)
	if err != nil {
		s.log.Error("查询文章所属合集失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	// 空列表必须是 [] 不是 null（docs/21 §一）
	list := make([]dto.CollectionCheckBriefDto, 0, len(collections))
	for _, c := range collections {
		list = append(list, dto.CollectionCheckBriefDto{
			ID:        c.ID,
			Name:      c.Name,
			IsPublic:  c.IsPublic,
			ItemCount: c.ItemCount,
		})
	}
	out := dto.CollectionCheckDto{InCollection: len(list) > 0, Collections: list}
	return &out, nil
}

// ArticleCollectionInfo 文章所在合集信息（GET /collection/article/:articleId/info）。
//
// 返回**作者**把这篇文章编入的合集，供文章详情页跳转「上一篇/下一篇」。
//
// # F-022（2026-12-10）：语义纠正 + 开放匿名
//
// 改前查的是 UserCollectionsContaining(**actor**.UserID, ...) ——「访客自己的合集」，
// 那是错的：**合集由作者设置**，一篇文章只能被它的作者放进合集；
// 浏览者的点赞/收藏是另外两张表（article_likes / article_favorites），可以被无数人操作。
//
// 后果：游客 401（前端文章详情页因此报错）、登录的非作者用户恒拿到空列表。
// 改后按**文章作者**查，且**未登录可用** —— 与 T-47 内嵌在文章详情里的
// article.collection 字段同口径（那个一直是对的）。
func (s *CollectionService) ArticleCollectionInfo(ctx context.Context, actor Actor, articleID string) (*dto.ArticleCollectionInfoDto, *errcode.Err) {
	authorID, e := s.authorOfArticle(ctx, articleID)
	if e != nil {
		return nil, e
	}
	mine, err := s.repo.AuthorCollectionsContaining(ctx, authorID, articleID)
	if err != nil {
		s.log.Error("查询文章合集归属失败", zap.Error(err))
		return nil, errcode.ErrInternal
	}
	// 空列表必须是 [] 不是 null（docs/21 §一）
	list := make([]dto.ArticleCollectionBriefDto, 0, len(mine))
	for _, c := range mine {
		list = append(list, dto.ArticleCollectionBriefDto{
			ID:       c.ID,
			Name:     c.Name,
			UserID:   c.UserID,
			IsPublic: c.IsPublic,
		})
	}
	out := dto.ArticleCollectionInfoDto{ArticleID: articleID, Collections: list}
	return &out, nil
}

// authorOfArticle 取文章作者 ID（F-022）。
//
// 文章不存在 → 404；无作者（历史孤儿数据）→ 返回空串，
// 上层据此给出空合集列表而不是报错 —— 没有作者就不可能有「作者的合集」。
func (s *CollectionService) authorOfArticle(ctx context.Context, articleID string) (string, *errcode.Err) {
	if s.arts == nil || articleID == "" {
		return "", nil
	}
	a, err := s.arts.FindByID(ctx, articleID)
	if err != nil || a == nil {
		return "", errcode.ErrNotFound
	}
	return strOrEmpty(a.AuthorID), nil
}

// buildItemViews 组装条目视图（批量取文章，避免 N+1）。
func (s *CollectionService) buildItemViews(ctx context.Context, items []model.CollectionItem, actor Actor) []CollectionItemView {
	out := make([]CollectionItemView, 0, len(items))
	if len(items) == 0 {
		return out
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ArticleID)
	}
	articleViews := s.buildArticleViewsFor(ctx, ids, actor)
	byID := map[string]*ArticleView{}
	for i := range articleViews {
		byID[articleViews[i].ID] = &articleViews[i]
	}
	for _, it := range items {
		v := CollectionItemView{
			ID:        it.ID,
			ArticleID: it.ArticleID,
			Sort:      it.Sort,
			// 字符串值类型：note 空时 ""（docs/21 §一）
			Note:      strOrEmpty(it.Note),
			CreatedAt: it.CreatedAt.Format(time.RFC3339),
		}
		if a, ok := byID[it.ArticleID]; ok {
			v.Article = a
		}
		out = append(out, v)
	}
	return out
}

// buildArticleViewsFor 合集条目内嵌文章视图（轻量：不含正文）。
//
// actor 必须透传（2026-12-04 F-017）：原实现写死 Actor{}，导致合集里的文章
// is_liked / is_favorited / user_reaction / author.is_followed 全是访客态零值 ——
// 用户在 /article 列表看到「已赞」，进合集却显示「未赞」。
func (s *CollectionService) buildArticleViewsFor(ctx context.Context, ids []string, actor Actor) []ArticleView {
	m, err := s.arts.FindByIDs(ctx, ids)
	if err != nil {
		s.log.Warn("批量查询合集文章失败", zap.Error(err))
		return nil
	}
	rows := articleListFromMap(m, ids)
	// 复用**装配好的** ArticleService（2026-12-04 F-017）：它带 tags/cats/authors/
	// thumbs/cfg，字段与 /article 列表完全一致。未注入时才回落最小构造
	// （BuildViews 已对 tags/cats 判空，不会再 panic，只是不内嵌标签与分类）。
	svc := s.artSvc
	if svc == nil {
		svc = &ArticleService{repo: s.arts, log: s.log}
	}
	return svc.BuildViews(ctx, rows, actor, false)
}

// toCollectionView 实体转视图。
//
// 三个可选字符串走 strOrEmpty（nil → ""），时间走 RFC3339：
// dto 层是值类型 string，不能把 *string 直接塞进来（那是 nil 来源）。
func toCollectionView(c model.Collection) CollectionView {
	return CollectionView{
		ID:          c.ID,
		Name:        c.Name,
		Description: strOrEmpty(c.Description),
		Avatar:      imageOf(nil, strOrEmpty(c.Avatar)),
		Cover:       imageOf(nil, strOrEmpty(c.Cover)),
		IsPublic:    c.IsPublic,
		Sort:        c.Sort,
		UserID:      c.UserID,
		ItemCount:   c.ItemCount,
		Views:       c.Views,
		CreatedAt:   c.CreatedAt.Format(time.RFC3339),
		UpdatedAt:   c.UpdatedAt.Format(time.RFC3339),
	}
}
