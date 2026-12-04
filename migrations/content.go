package migrations

import (
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"gorm.io/gorm"
)

// ContentModels 内容域实体清单（文章 / 评论 / 合集 / 标签 / 分类）。
func ContentModels() []interface{} {
	return []interface{}{
		&model.Article{},
		&model.ArticleTag{},
		&model.ArticleLike{},
		&model.ArticleFavorite{},
		&model.ArticleDislike{},
		&model.BrowseHistory{},
		&model.Download{},
		&model.Comment{},
		&model.CommentLike{},
		&model.Collection{},
		&model.CollectionItem{},
		&model.Tag{},
		&model.TagFollow{},
		&model.Category{},
	}
}

// MigrateContent 迁移内容域实体。
func MigrateContent(db *gorm.DB) error {
	if err := db.AutoMigrate(ContentModels()...); err != nil {
		return err
	}
	if err := fixCollectionIDColumns(db); err != nil {
		return err
	}
	return fixSoftDeleteUniqueIndexes(db)
}

// fixSoftDeleteUniqueIndexes 把「软删表 + 不含 deleted_at 的唯一索引」改成**部分唯一索引**
// （只约束未删除行）。2026-12-04 F-018。
//
// # 为什么必须改
//
// 这些关系表都嵌 BaseModel（带 soft_delete.DeletedAt），取消操作走 GORM 软删
// （`Delete(&model.X{})` → UPDATE deleted_at）。但 AutoMigrate 建的唯一索引是
// `UNIQUE (user_id, tag_id)` —— **不含 deleted_at**，于是软删的旧行仍占着唯一键：
//
//	用户关注标签 → 取消（软删，行还在）→ 再关注
//	  FindFollow 走软删过滤 → 查不到 → 判定「未关注」
//	  INSERT → duplicate key violates uk_tag_follows_user_tag (SQLSTATE 23505)
//	  → 接口 500
//
// 而列表接口过滤 deleted_at=0 也查不到 → 前端显示「未关注」。
// 用户陷入「显示未关注，一点关注就 500」的死循环，且**无法自愈**。
//
// # 原仓库怎么做的
//
// tmp/picart/src/modules/tag/entities/tag-follow.entity.ts **没有 DeleteDateColumn**，
// unfollowTag 用 `repository.remove()` 是**硬删**，所以 @Unique(["userId","tagId"]) 不冲突。
// 我们迁移时加了软删却没调整索引 —— 属迁移引入的缺陷，不是原设计问题。
//
// # 为什么选部分索引而不是改硬删
//
// 部分索引 `WHERE deleted_at = 0` 保留软删的审计价值（能查历史关注记录），
// 同时让「同一对 (user,tag) 最多一条活跃记录」的语义成立。
// 改硬删也能修，但会丢掉历史数据，且与全站软删口径不一致。
//
// # 幂等性
//
// DROP INDEX IF EXISTS + CREATE UNIQUE INDEX IF NOT EXISTS，重复执行无副作用。
// AutoMigrate **不会**重建被删掉的索引吗？会 —— 它按 gorm tag 发现索引缺失就重建。
// 所以本函数必须在 AutoMigrate **之后**调用（当前正是如此），
// 每次启动都是「AutoMigrate 建全量索引 → 本函数换成部分索引」，结果稳定。
//
// ⚠️ 运维注意：对运行中服务改索引会让 PG prepared statement 缓存失效
// （cached plan must not change result type），必须重启 —— 正常部署流程天然包含。
func fixSoftDeleteUniqueIndexes(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	// 表名 / 索引名 / 唯一列（顺序与原索引一致，避免影响既有查询计划）
	specs := []struct{ table, index, cols string }{
		{"tag_follows", "uk_tag_follows_user_tag", "user_id, tag_id"},
		{"comment_likes", "uk_comment_likes_user_comment", "comment_id, user_id"},
		{"article_favorites", "uk_article_favorites_user_article", "user_id, article_id"},
		{"article_dislikes", "uk_article_dislikes_user_article", "user_id, article_id"},
		// browse_histories（2026-12-04 F-019）：删除/清空历史走软删，
		// 之后再看同一篇文章会 INSERT 撞唯一键。F-018 同类问题。
		{"browse_histories", "uk_browse_histories_user_article", "user_id, article_id"},
	}
	for _, sp := range specs {
		if err := db.Exec(`DROP INDEX IF EXISTS ` + sp.index).Error; err != nil {
			return err
		}
		stmt := `CREATE UNIQUE INDEX IF NOT EXISTS ` + sp.index +
			` ON ` + sp.table + ` (` + sp.cols + `) WHERE deleted_at = 0`
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// fixCollectionIDColumns 把 collections / collection_items 的 id 从 char(36) 改成 varchar(36)。
//
// 为什么需要：BaseModel.ID 声明的是 varchar(36)，但这两张表建表时用了 char(36)。
// char 是**定长空格填充**类型 —— 生产用 UUID（恰好 36 字符）看不出问题，
// 但任何短于 36 的 ID（测试数据、手工插入、将来非 UUID 主键）都会被补尾随空格，
// 导致 API 返回 `"item_id": "ci-aaaa-0001                        "`，
// 前端拿这个 ID 再请求会因空格匹配不上而 404。
//
// AutoMigrate **不会**自动改已有列的类型（只加列/加索引），所以必须显式 ALTER。
// ALTER 是幂等的：已经是 varchar 时再执行一次无副作用。
//
// ⚠️ 运维注意：对**正在运行**的服务执行此 ALTER 会让 PostgreSQL 的 prepared statement
// 缓存失效（报 `cached plan must not change result type`），必须重启服务。
// 正常部署流程（上传二进制 → 重建容器）天然包含重启，不受影响。
func fixCollectionIDColumns(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	for _, stmt := range []string{
		`ALTER TABLE collections ALTER COLUMN id TYPE varchar(36)`,
		`ALTER TABLE collection_items ALTER COLUMN id TYPE varchar(36)`,
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}
