package repository

import (
	"context"

	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"gorm.io/gorm"
)

// CollectionRepository 合集域数据访问。
type CollectionRepository struct{ db *gorm.DB }

// NewCollectionRepository 构造合集仓储。
func NewCollectionRepository(db *gorm.DB) *CollectionRepository {
	return &CollectionRepository{db: db}
}

// DB 底层连接。
func (r *CollectionRepository) DB() *gorm.DB { return r.db }

// WithTx 绑定事务。
func (r *CollectionRepository) WithTx(tx *gorm.DB) *CollectionRepository {
	return &CollectionRepository{db: tx}
}

// CollectionListQuery 合集列表条件。
type CollectionListQuery struct {
	UserID  string
	Keyword string
	SortBy  string // sort / latest / itemCount / views
	SortOrd string // ASC / DESC
	Page    int
	Limit   int
}

// List 分页查询合集。
func (r *CollectionRepository) List(ctx context.Context, q CollectionListQuery) ([]model.Collection, int64, error) {
	base := r.db.WithContext(ctx).Model(&model.Collection{})
	if q.UserID != "" {
		base = base.Where("user_id = ?", q.UserID)
	}
	if q.Keyword != "" {
		base = base.Where("name ILIKE ?", "%"+q.Keyword+"%")
	}

	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	ord := "DESC"
	if q.OrdIsASC() {
		ord = "ASC"
	}
	column := "sort"
	switch q.SortBy {
	case "latest", "createdAt":
		column = "created_at"
	case "itemCount":
		column = "item_count"
	case "views":
		column = "views"
	}

	var rows []model.Collection
	err := base.Order(column + " " + ord + ", created_at DESC").
		Offset(offsetOf(q.Page, q.Limit)).Limit(limitOf(q.Limit)).Find(&rows).Error
	return rows, total, err
}

// OrdIsASC 排序方向是否升序。
func (q CollectionListQuery) OrdIsASC() bool { return q.SortOrd == "ASC" }

// FindByID 按主键取合集。
func (r *CollectionRepository) FindByID(ctx context.Context, id string) (*model.Collection, error) {
	var c model.Collection
	if err := r.db.WithContext(ctx).First(&c, "id = ?", id).Error; err != nil {
		return nil, err
	}
	return &c, nil
}

// Create 落库合集。
func (r *CollectionRepository) Create(ctx context.Context, c *model.Collection) error {
	return r.db.WithContext(ctx).Create(c).Error
}

// Save 保存合集。
func (r *CollectionRepository) Save(ctx context.Context, c *model.Collection) error {
	return r.db.WithContext(ctx).Save(c).Error
}

// UpdateFields 局部更新合集。
func (r *CollectionRepository) UpdateFields(ctx context.Context, id string, fields map[string]interface{}) error {
	if len(fields) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&model.Collection{}).Where("id = ?", id).Updates(fields).Error
}

// SoftDelete 软删除合集。
func (r *CollectionRepository) SoftDelete(ctx context.Context, id string) error {
	return r.db.WithContext(ctx).Where("id = ?", id).Delete(&model.Collection{}).Error
}

// IncrCounter 原子增减合集计数（item_count/views）。
func (r *CollectionRepository) IncrCounter(ctx context.Context, id, column string, delta int) error {
	expr := gorm.Expr(column+" + ?", delta)
	if delta < 0 {
		expr = gorm.Expr("GREATEST("+column+" + ?, 0)", delta)
	}
	return r.db.WithContext(ctx).Model(&model.Collection{}).Where("id = ?", id).
		UpdateColumn(column, expr).Error
}

// ---------- 合集项 ----------

// FindItem 查合集内某文章项。
func (r *CollectionRepository) FindItem(ctx context.Context, collectionID, articleID string) (*model.CollectionItem, error) {
	var it model.CollectionItem
	if err := r.db.WithContext(ctx).
		Where("collection_id = ? AND article_id = ?", collectionID, articleID).
		First(&it).Error; err != nil {
		return nil, err
	}
	return &it, nil
}

// CreateItem 新增合集项。
func (r *CollectionRepository) CreateItem(ctx context.Context, it *model.CollectionItem) error {
	return r.db.WithContext(ctx).Create(it).Error
}

// UpdateItemFields 更新合集项（排序/备注）。
func (r *CollectionRepository) UpdateItemFields(ctx context.Context, id string, fields map[string]interface{}) error {
	if len(fields) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Model(&model.CollectionItem{}).Where("id = ?", id).Updates(fields).Error
}

// DeleteItem 删除合集项。
func (r *CollectionRepository) DeleteItem(ctx context.Context, collectionID, articleID string) error {
	return r.db.WithContext(ctx).
		Where("collection_id = ? AND article_id = ?", collectionID, articleID).
		Delete(&model.CollectionItem{}).Error
}

// DeleteItemsByCollection 清空合集内全部项（合集删除级联）。
func (r *CollectionRepository) DeleteItemsByCollection(ctx context.Context, collectionID string) error {
	return r.db.WithContext(ctx).Where("collection_id = ?", collectionID).
		Delete(&model.CollectionItem{}).Error
}

// ListItems 分页取合集项（合集中排序优先）。
func (r *CollectionRepository) ListItems(ctx context.Context, collectionID string, page, limit int) ([]model.CollectionItem, int64, error) {
	base := r.db.WithContext(ctx).Model(&model.CollectionItem{}).Where("collection_id = ?", collectionID)
	var total int64
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.CollectionItem
	err := base.Order("sort DESC, created_at DESC").
		Offset((page - 1) * limit).Limit(limit).Find(&rows).Error
	return rows, total, err
}

// AllItems 取合集全部项（无分页，用于详情聚合）。
func (r *CollectionRepository) AllItems(ctx context.Context, collectionID string) ([]model.CollectionItem, error) {
	var rows []model.CollectionItem
	err := r.db.WithContext(ctx).Where("collection_id = ?", collectionID).
		Order("sort DESC, created_at DESC").Find(&rows).Error
	return rows, err
}

// UserCollectionsContaining 查用户哪些合集包含指定文章（对齐 /collection/check/:articleId）。
func (r *CollectionRepository) UserCollectionsContaining(ctx context.Context, userID, articleID string) ([]model.Collection, error) {
	var collections []model.Collection
	err := r.db.WithContext(ctx).Model(&model.Collection{}).
		Where("user_id = ? AND id IN (SELECT collection_id FROM collection_items WHERE article_id = ?)",
			userID, articleID).
		Order("sort DESC, created_at DESC").Find(&collections).Error
	return collections, err
}

// NextItemSort 合集内下一个排序值（追加到最前）。
func (r *CollectionRepository) NextItemSort(ctx context.Context, collectionID string) (int, error) {
	var max int
	err := r.db.WithContext(ctx).Model(&model.CollectionItem{}).
		Where("collection_id = ?", collectionID).
		Select("COALESCE(MAX(sort),0)").Scan(&max).Error
	return max + 1, err
}

// ---------- 文章详情的合集导航（2026-12-03 用户指定） ----------

// AuthorCollectionItem 查「文章作者自己创建的、包含该文章的」最新合集项。
//
// 对齐原仓库 article.service.ts:1224：
//
//	where: { articleId, userId: author.id }, order: { createdAt: DESC }
//
// 为什么限定 userId = 作者：别人把这篇文章收进自己的收藏夹，
// 不应该让文章详情页出现那个人的合集导航 —— 导航是作者对自己作品的编排。
// 查不到返回 (nil, nil)（文章不在任何作者合集里，属正常情况）。
func (r *CollectionRepository) AuthorCollectionItem(ctx context.Context, articleID, authorID string) (*model.CollectionItem, error) {
	if articleID == "" || authorID == "" {
		return nil, nil
	}
	var it model.CollectionItem
	err := r.db.WithContext(ctx).
		Where("article_id = ? AND user_id = ?", articleID, authorID).
		Order("created_at DESC").First(&it).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &it, nil
}

// CollectionNavItem 合集导航项（只取导航所需字段，不加载文章正文）。
//
// 对齐原仓库的 select 列表：item.id / item.articleId / item.sort / item.createdAt
// + article.id / article.title / article.cover / article.status。
type CollectionNavItem struct {
	ItemID    string `gorm:"column:item_id"`
	ArticleID string `gorm:"column:article_id"`
	Sort      int    `gorm:"column:sort"`
	Title     string `gorm:"column:title"`
	Cover     string `gorm:"column:cover"`
	Status    string `gorm:"column:status"`
}

// PublishedNavItems 取合集内**已发布**文章的导航项，按 sort ASC, created_at DESC。
//
// ⚠️ 排序与 ListItems（sort DESC）**相反** —— 这是有意的：
// 列表页展示用 DESC（新加的在前），而上下篇导航用 ASC（阅读顺序，第 1 篇 → 第 N 篇），
// 对齐原仓库 article.service.ts:1253 `.orderBy("item.sort", "ASC")`。
//
// JOIN articles 过滤 status='PUBLISHED'：草稿/待审核的文章不出现在导航里，
// 否则读者点「下一篇」会跳到 403。
func (r *CollectionRepository) PublishedNavItems(ctx context.Context, collectionID string) ([]CollectionNavItem, error) {
	var rows []CollectionNavItem
	err := r.db.WithContext(ctx).
		Table("collection_items AS ci").
		Select("ci.id AS item_id, ci.article_id AS article_id, ci.sort AS sort, a.title AS title, a.cover AS cover, a.status AS status").
		Joins("JOIN articles AS a ON a.id = ci.article_id AND a.deleted_at = 0").
		Where("ci.collection_id = ? AND ci.deleted_at = 0 AND a.status = ?", collectionID, model.ArticleStatusPublished).
		Order("ci.sort ASC, ci.created_at DESC").
		Scan(&rows).Error
	return rows, err
}

// AuthorCollectionItemRow 批量查询的行（带 article_id / user_id 用于归组）。
type AuthorCollectionItemRow struct {
	model.CollectionItem
}

// AuthorCollectionItemsBatch 批量查「各文章作者自己的、包含该文章的」最新合集项。
//
// 为什么批量：列表页一页 20 篇，逐篇调 AuthorCollectionItem 是 20 次 SQL。
// 这里一次 IN 查询拿回所有候选行，按 created_at DESC 排序后在内存里
// 对每个 (article_id, user_id) 只保留第一条（= 最新），与单条版语义一致。
//
// pairs 是 (articleID, authorID) 组合；authorID 为空的文章直接跳过。
func (r *CollectionRepository) AuthorCollectionItemsBatch(ctx context.Context, articleIDs []string) ([]model.CollectionItem, error) {
	if len(articleIDs) == 0 {
		return nil, nil
	}
	var rows []model.CollectionItem
	err := r.db.WithContext(ctx).
		Where("article_id IN ?", articleIDs).
		Order("created_at DESC").Find(&rows).Error
	return rows, err
}

// ByIDs 批量取合集（一次 IN 查询）。返回 map[collectionID]model.Collection。
func (r *CollectionRepository) ByIDs(ctx context.Context, ids []string) (map[string]model.Collection, error) {
	out := make(map[string]model.Collection, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	var rows []model.Collection
	if err := r.db.WithContext(ctx).Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return out, err
	}
	for _, c := range rows {
		out[c.ID] = c
	}
	return out, nil
}

// PublishedNavItemsBatch 批量取多个合集的已发布导航项。
//
// 返回 map[collectionID][]CollectionNavItem，每个合集内按 sort ASC, created_at DESC。
// 一次 IN 查询 + JOIN，避免「每篇文章查一次合集项」的 N+1。
func (r *CollectionRepository) PublishedNavItemsBatch(ctx context.Context, collectionIDs []string) (map[string][]CollectionNavItem, error) {
	out := make(map[string][]CollectionNavItem, len(collectionIDs))
	if len(collectionIDs) == 0 {
		return out, nil
	}
	type row struct {
		CollectionID string `gorm:"column:collection_id"`
		CollectionNavItem
	}
	var rows []row
	err := r.db.WithContext(ctx).
		Table("collection_items AS ci").
		Select("ci.collection_id AS collection_id, ci.id AS item_id, ci.article_id AS article_id, ci.sort AS sort, a.title AS title, a.cover AS cover, a.status AS status").
		Joins("JOIN articles AS a ON a.id = ci.article_id AND a.deleted_at = 0").
		Where("ci.collection_id IN ? AND ci.deleted_at = 0 AND a.status = ?", collectionIDs, model.ArticleStatusPublished).
		Order("ci.collection_id ASC, ci.sort ASC, ci.created_at DESC").
		Scan(&rows).Error
	if err != nil {
		return out, err
	}
	for _, rw := range rows {
		out[rw.CollectionID] = append(out[rw.CollectionID], rw.CollectionNavItem)
	}
	return out, nil
}

// AuthorCollectionsContaining 查**文章作者**把这篇文章放进的合集（F-022，2026-12-10）。
//
// # 与 UserCollectionsContaining 的本质区别
//
// 合集是**作者对作品的编排**，不是浏览者的收藏：
//   - 一篇文章只能被**它的作者**放进合集（一对多：作者的多个合集）
//   - 但可以被**无数浏览者**点赞/收藏（那是 article_likes / article_favorites）
//
// 所以「这篇文章属于哪个合集」的答案**与访客是谁无关**，游客也该看得到。
// UserCollectionsContaining(viewerID, ...) 查的是「访客自己的合集」——
// 那是错的语义，会让游客拿到 401、让登录用户看到空列表。
//
// # 双重校验
//
//	collections.user_id = 文章作者          （合集归属）
//	collection_items.user_id = 文章作者     （放入动作的执行者）
//
// 两条都要，与 T-47 的 attachCollections 同口径 —— 防止历史脏数据里
// 出现「别人的合集引用了这篇文章」被误当成作者编排。
func (r *CollectionRepository) AuthorCollectionsContaining(ctx context.Context, authorID, articleID string) ([]model.Collection, error) {
	if authorID == "" || articleID == "" {
		return nil, nil
	}
	var collections []model.Collection
	err := r.db.WithContext(ctx).Model(&model.Collection{}).
		Where("user_id = ? AND id IN (?)", authorID,
			r.db.Model(&model.CollectionItem{}).
				Select("collection_id").
				Where("article_id = ? AND user_id = ?", articleID, authorID)).
		Order("sort DESC, created_at DESC").Find(&collections).Error
	return collections, err
}
