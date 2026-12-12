// 基础设施域实体迁移（上传文件表 + 系统配置表）。
//
// 独立成文件，避免多成员并行时同时修改 migrate.go 的 AutoMigrate 列表
// （与 ops.go 同一模式，由 migrate.go 的 Run 依次调用各域 Migrate*）。
package migrations

import (
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"gorm.io/gorm"
	"strings"
)

// InfraModels 基础设施域全部实体（顺序按依赖：无外键，配置表先建）。
func InfraModels() []interface{} {
	return []interface{}{
		&model.Config{},    // config 表：系统配置 + 敏感词
		&model.Upload{},    // uploads 表：上传文件
		&model.SearchLog{}, // search_logs 表：检索日志（热门搜索词聚合，keyword+created_at 联合索引）
	}
}

// MigrateInfra 执行基础设施域 AutoMigrate。
func MigrateInfra(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	if err := db.AutoMigrate(InfraModels()...); err != nil {
		return err
	}
	// 先归一签名再建唯一索引：若老数据里有 NULL 与 '' 并存，先归一才能让索引口径统一。
	if err := fixUploadWatermarkSigBackfill(db); err != nil {
		return err
	}
	if err := fixUploadHashIndex(db); err != nil {
		return err
	}
	return ensureUploadPathNormIndex(db)
}

// ensureUploadPathNormIndex 建「归一化 path」表达式索引，供缩略图批量解析用。
//
// 为什么需要：缩略图解析要把图片 URL 映射回 uploads 行（取 thumbnails jsonb），
// 一篇文章列表就是几十个图片 —— 必须 IN 批量查且走索引。
// 但库里 `path` 是历史遗留的 Windows 反斜杠 + 带 uploads/ 前缀
// （`uploads\2026\11\19\..\hash.png`），而归一化入参是不带前缀的正斜杠路径，
// 两边形状不同 → 只能在 SQL 侧用表达式归一化后比较，普通 btree 索引因此失效，
// 必须建**表达式索引**。
//
// ⚠️ 表达式必须与 internal/service/thumbnail_resolver.go 的 thumbnailNormExpr
// **逐字一致**，改一处必须同步另一处，否则查询退回全表扫（EXPLAIN 可验证）。
func ensureUploadPathNormIndex(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	// ⚠️ 表达式与 internal/service/thumbnail_resolver.go 的 thumbnailNormExpr 逐字一致。
	// 老索引（用 '^/?uploads/' 那版）必须先删：表达式变了同名索引不会自动重建。
	if err := db.Exec(`DROP INDEX IF EXISTS idx_uploads_path_norm`).Error; err != nil {
		return err
	}
	return db.Exec(`
		CREATE INDEX idx_uploads_path_norm
		ON uploads (regexp_replace(ltrim(replace(path, '\', '/'), '/'), '^uploads/', ''))
	`).Error
}

// fixUploadHashIndex 把 uploads 的单列唯一索引 hash 换成复合唯一 (hash, scene)。
//
// # 为什么必须单独做
//
// AutoMigrate 只会**新增**索引，不会删旧的。模型里把 Hash 的 uniqueIndex 去掉后，
// 老库里那条 `idx_uploads_hash UNIQUE (hash)` 依然存在 —— 于是：
//
//	· 同一张图先传 /upload/file（水印）再传 /upload/avatar（无水印）
//	· 去重查询按 (hash, scene) 查不到 → 走新建流程
//	· INSERT 撞上老的单列唯一约束 → 500 duplicate key
//
// # 为什么改成复合
//
// 水印图与无水印图是**不同产物**，内容 hash 相同但必须各存一行。
// 唯一性应当表达为「同一内容在每个场景下只有一行」= UNIQUE (hash, scene)。
//
// 幂等：DROP IF EXISTS + CREATE IF NOT EXISTS，重复启动安全。
func fixUploadHashIndex(db *gorm.DB) error {
	// 仅 PostgreSQL：其它方言（测试用内存库）没有这套语法，直接跳过。
	if db.Dialector.Name() != "postgres" {
		return nil
	}

	// ① 删掉历史的单列唯一索引
	if err := db.Exec(`DROP INDEX IF EXISTS idx_uploads_hash`).Error; err != nil {
		return err
	}

	// ② 唯一索引升级为三列 (hash, scene, watermark_sig)（T-53，2026-12-11）。
	//
	// 改前是 (hash, scene)。T-53 让同一张图可按不同水印参数上传 —— 它们是不同产物，
	// 两列索引会把第二次上传直接撞成 500 duplicate key。
	//
	// 老记录 watermark_sig 由 AutoMigrate 补成默认值 ''（= 沿用后台默认），
	// 与代码里「签名 D 归一成空串」一致，所以老数据无需回填。
	//
	// 先 DROP 再 CREATE 而非 IF NOT EXISTS：名字换了（旧 idx_upload_hash_scene），
	// 旧索引若不删会继续以两列口径拦截。顺序不能反 —— 先建新再删旧也可以，
	// 但新索引创建失败时旧索引仍在，更安全；这里选择先删后建，因为
	// 中间窗口内 photo 上传并发撞重复的概率极低且失败可重试，而「忘了删旧索引」是静默的。
	if err := db.Exec(`DROP INDEX IF EXISTS idx_upload_hash_scene`).Error; err != nil {
		return err
	}
	// 旧的同名**全量**索引也要删：它不带 WHERE，与下面要建的部分索引同名。
	// `CREATE … IF NOT EXISTS` 遇到同名索引会直接跳过，部分索引就永远建不上来 ——
	// 老库（T-53 部署过的）正处于这个状态。先查它是否带 WHERE，带才保留。
	var def string
	_ = db.Raw(`SELECT indexdef FROM pg_indexes WHERE indexname = 'idx_upload_hash_scene_sig'`).Scan(&def).Error
	if def != "" && !strings.Contains(def, "WHERE") {
		if err := db.Exec(`DROP INDEX IF EXISTS idx_upload_hash_scene_sig`).Error; err != nil {
			return err
		}
	}
	// 注意：若已存在「同 hash 同 scene 同 sig」的重复行，这条会失败 ——
	// 那说明历史上出过 bug，需要人工合并而不是静默跳过。
	//
	// 索引用**裸列** watermark_sig，不带 COALESCE：查询条件也用裸列，两边一致才能走索引。
	// 列是 NOT NULL DEFAULT ''，AutoMigrate 给老行补的就是默认值 ''；
	// 下面 fixUploadWatermarkSigBackfill 再兜一次 NULL（防个别库把加列补成了 NULL）。
	// 三列与模型 tag 的 uniqueIndex:idx_upload_hash_scene_sig 同名，AutoMigrate 会识别为已存在。
	// ⚠️ 必须是**部分索引** `WHERE deleted_at = 0`（T-54 真机踩到）。
	//
	// uploads 走软删。全量唯一索引里，被删的行仍占着 (hash, scene, sig) 这个键 ——
	// 去重查询带 deleted_at=0 过滤所以查不到它，于是走新建流程，INSERT 直接撞键 → 500。
	// 后果是「一张图只要删过一次，同一张图就再也传不上来」。
	// 以前只有管理员能删所以没暴露；T-54 把删除放开给上传者本人后，这会立刻变成高频问题。
	// 与 F-018 的四张关系表同一做法。
	return db.Exec(`
		CREATE UNIQUE INDEX IF NOT EXISTS idx_upload_hash_scene_sig
		ON uploads (hash, scene, watermark_sig) WHERE deleted_at = 0
	`).Error
}

// fixUploadWatermarkSigBackfill 把 watermark_sig 里的 'D' 归一成 ”（T-53）。
//
// 代码约定「沿用默认」的签名是空串（与加列之前的老记录兼容），
// 但若有过任何中间版本写入了字面 'D'，这里统一纠正，避免去重查不到。
// 幂等：没有 'D' 时 UPDATE 0 行。
// 兼容两类脏值：字面 'D'（中间版本写入的「沿用默认」）与 NULL（加列时未带默认值）。
// 两者都归一成 ”，与代码里 Signature()=="D" → 查询键 "" 的约定一致。
// 必须在唯一索引之前或之后跑都行（归一只会减少重复，不会制造重复），但必须在服务开始写入前跑完。
func fixUploadWatermarkSigBackfill(db *gorm.DB) error {
	return db.Exec(`UPDATE uploads SET watermark_sig = '' WHERE watermark_sig IS NULL OR watermark_sig = 'D'`).Error
}
