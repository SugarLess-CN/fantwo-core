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
	return fixCollectionIDColumns(db)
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
