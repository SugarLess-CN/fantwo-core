// Package model 基础设施域实体：上传文件表（upload）。
//
// 对齐原 TypEORM 实体 tmp/picart/src/modules/upload/entities/upload.entity.ts：
// 字段、枚举、默认值逐一平移；主键按骨架约定用 UUID varchar(36)（docs/04 §5.4）。
// original / thumbnails / videoCompressionJob / auditResult 在原实体中是 json 列，
// Go 侧统一以 jsonb 文本列承载（UploadJSON），由 service 层序列化/反序列化，
// 对外响应再由 service 组装成结构化对象——避免给每个嵌套结构写 Valuer/Scanner。
package model

import "gorm.io/gorm"

// 上传存储类型（原 UploadStorageType）。
const (
	UploadStorageLocal = "local"
	UploadStorageS3    = "s3"
)

// 视频压缩状态（原 videoCompressionStatus enum）。
const (
	VideoCompressionPending    = "pending"
	VideoCompressionProcessing = "processing"
	VideoCompressionCompleted  = "completed"
	VideoCompressionFailed     = "failed"
)

// 图片审核状态（原 auditStatus enum）。
const (
	UploadAuditPending  = "pending"
	UploadAuditApproved = "approved"
	UploadAuditRejected = "rejected"
)

// UploadThumbnail 缩略图信息（原 ThumbnailInfo）。
type UploadThumbnail struct {
	Name   string `json:"name"`   // 尺寸名：thumb / small / medium / large
	URL    string `json:"url"`    // 访问 URL
	Path   string `json:"path"`   // 存储路径（本地磁盘路径或对象 key）
	Size   int64  `json:"size"`   // 字节数
	Width  int    `json:"width"`  // 宽
	Height int    `json:"height"` // 高
}

// UploadOriginal 原图信息（原 OriginalInfo，压缩后保留原图时写入）。
type UploadOriginal struct {
	URL    string `json:"url"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// UploadVideoJob 视频压缩任务信息（原 videoCompressionJob）。
type UploadVideoJob struct {
	OriginalSize    int64   `json:"original_size"`
	CompressedSize  int64   `json:"compressed_size"`
	CompressionRate float64 `json:"compression_ratio"`
	StartedAt       int64   `json:"started_at"`             // 毫秒时间戳
	CompletedAt     int64   `json:"completed_at,omitempty"` // 毫秒时间戳
	Error           string  `json:"error,omitempty"`
}

// Upload 上传文件表（原 uploads 表）。
//
// TableName 显式指定表名：GORM 默认复数化为 uploads，与原表名一致，此处写明避免歧义。
type Upload struct {
	BaseModel

	// Hash 文件 sha256（去重标识）。
	//
	// ⚠️ **不能是单列唯一索引**（2026-11-28 修）：水印图（image）与无水印图（avatar）
	// 内容完全相同但产物不同，必须各存一行。单列唯一会让第二次插入直接 500
	// （duplicate key value violates unique constraint）。
	// 唯一性由 (hash, scene) 复合索引表达，见下方 TableName 之后的注释。
	Hash         string `gorm:"column:hash;type:varchar(128);not null;uniqueIndex:idx_upload_hash_scene_sig,priority:1;where:deleted_at = 0" json:"hash"`
	OriginalName string `gorm:"column:original_name;type:varchar(255);not null" json:"original_name"`
	Storage      string `gorm:"column:storage;type:varchar(16);not null;default:local" json:"storage"`
	Filename     string `gorm:"column:filename;type:varchar(255);not null" json:"filename"`
	Path         string `gorm:"column:path;type:text;not null" json:"path"`
	URL          string `gorm:"column:url;type:text;not null" json:"url"`
	Size         int64  `gorm:"column:size;not null;default:0" json:"size"`
	MimeType     string `gorm:"column:mime_type;type:varchar(128);not null" json:"mime_type"`

	ReferenceCount int `gorm:"column:reference_count;not null;default:1" json:"reference_count"`

	OriginalJSON string `gorm:"column:original;type:jsonb" json:"-"`
	ThumbsJSON   string `gorm:"column:thumbnails;type:jsonb" json:"-"`

	Processed   bool `gorm:"column:processed;not null;default:false" json:"processed"`
	Watermarked bool `gorm:"column:watermarked;not null;default:false" json:"watermarked"`

	// WatermarkOverrideJSON 本次上传的请求级水印覆盖（T-53，jsonb，可为 NULL）。
	// 记下「这张图当时是按什么参数打的」—— 异步补处理 / 迁移 / 重新出图都要按原参数重跑，
	// 否则后台默认值变了之后补出来的图与原图不一致。
	// NULL = 当时沿用后台默认。序列化失败时退化为不落库（不影响上传本身）。
	// ⚠️ 必须是 *string：jsonb 列只接受合法 JSON 或 NULL，空串会报 22P02 invalid input syntax。
	// nil = 当时沿用后台默认（列存 NULL）。
	WatermarkOverrideJSON *string `gorm:"column:watermark_override;type:jsonb" json:"-"`
	// WatermarkSig 覆盖参数的签名，参与去重键（见 WatermarkOverride.Signature）。
	// 普通列而非表达式索引：去重是高频路径，每次上传都算 JSON 哈希不划算。
	WatermarkSig string `gorm:"column:watermark_sig;type:varchar(64);not null;default:'';uniqueIndex:idx_upload_hash_scene_sig,priority:3;where:deleted_at = 0" json:"-"`

	VideoCompressionStatus string `gorm:"column:video_compression_status;type:varchar(16);not null;default:pending;index:idx_upload_video_status" json:"video_compression_status"`
	VideoJobJSON           string `gorm:"column:video_compression_job;type:jsonb" json:"-"`

	// Scene 上传场景（avatar / image / other）：avatar 不加水印（对齐原 skipScenes）
	// Scene 上传场景（avatar / image / other）：avatar 不加水印。
	//
	// 与 Hash 组成**复合唯一索引** idx_upload_hash_scene：
	// 同一份内容在每个场景下只存一行，跨场景互不影响。
	Scene string `gorm:"column:scene;type:varchar(16);not null;default:image;index:idx_upload_scene;uniqueIndex:idx_upload_hash_scene_sig,priority:2;where:deleted_at = 0" json:"scene"`
	// UserID 上传者（游客上传为 NULL）；水印取昵称、管理端按人筛选都用它
	UserID *string `gorm:"column:user_id;type:varchar(36);index:idx_upload_user" json:"user_id"`

	AuditStatus   string `gorm:"column:audit_status;type:varchar(16);not null;default:pending" json:"audit_status"`
	AuditResultJS string `gorm:"column:audit_result;type:jsonb" json:"-"`
}

// TableName 表名（对齐原 TypeORM uploads）。
func (Upload) TableName() string { return "uploads" }

// BeforeCreate 落库前补默认值：jsonb 列不接受空字符串（PG 22P02），
// 未填写的 json 列统一写 JSON null；同时保留 BaseModel 的 UUID 主键生成。
func (u *Upload) BeforeCreate(tx *gorm.DB) error {
	if err := u.BaseModel.BeforeCreate(tx); err != nil {
		return err
	}
	if u.OriginalJSON == "" {
		u.OriginalJSON = "null"
	}
	if u.ThumbsJSON == "" {
		u.ThumbsJSON = "null"
	}
	if u.VideoJobJSON == "" {
		u.VideoJobJSON = "null"
	}
	if u.AuditResultJS == "" {
		u.AuditResultJS = "null"
	}
	return nil
}
