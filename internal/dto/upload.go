package dto

// 本文件覆盖 upload 域（上传记录、上传配置、S3 直传、迁移补偿）的全部对外
// 请求与响应结构。
//
// 字段来源（不是想象，逐条可追）：
//   - UploadDto      ← internal/handler/upload.go 的 infraFormatUpload（22 个键）
//   - UploadConfigDto ← internal/service/infra/storage.go 的 GetUploadConfig（8 段）
//   - PresignResultDto / ConfirmUploadRequest ← internal/service/infra/storage.go 的 S3Presign / S3Confirm
//   - Migration*Dto  ← internal/service/infra/migration.go 的三个 Result 结构
//
// 空值规则（docs/21-JSON序列化规范.md）：
//   - 字符串 → 值类型 string，空时 ""（不用 *string，指针只会带来 null）
//   - 数组   → 去掉 omitempty，赋值时必须 make([]T, 0, n)，空时 []
//   - 对象   → *T + omitempty，空时整个字段不传
//   - 时间   → *string + omitempty，空时整个字段不传（不传 ""、不传零值）

// ---------------------------------------------------------------------------
// 上传记录（响应）
// ---------------------------------------------------------------------------

// UploadThumbnailDto 缩略图项（model.UploadThumbnail，5 字段）。
type UploadThumbnailDto struct {
	Name   string `json:"name" example:"medium"`
	URL    string `json:"url" example:"https://cdn.example.com/uploads/a-medium.webp"`
	Path   string `json:"path" example:"uploads/2026/11/25/a-medium.webp"`
	Size   int64  `json:"size" example:"20480"`
	Width  int    `json:"width" example:"800"`
	Height int    `json:"height" example:"600"`
}

// UploadOriginalDto 压缩后保留的原图信息（model.UploadOriginal，5 字段）。
type UploadOriginalDto struct {
	URL    string `json:"url" example:"https://cdn.example.com/uploads/a-original.webp"`
	Path   string `json:"path" example:"uploads/2026/11/25/a-original.webp"`
	Size   int64  `json:"size" example:"102400"`
	Width  int    `json:"width" example:"1920"`
	Height int    `json:"height" example:"1080"`
}

// UploadVideoJobDto 视频压缩任务信息（model.UploadVideoJob，6 字段）。
//
// completedAt / error 无值时整个字段不传（对象内的可选标量，不是集合）。
type UploadVideoJobDto struct {
	OriginalSize    int64   `json:"original_size" example:"10485760"`
	CompressedSize  int64   `json:"compressed_size" example:"3145728"`
	CompressionRate float64 `json:"compression_ratio" example:"70"`
	StartedAt       int64   `json:"started_at" example:"1795540372656"`
	CompletedAt     int64   `json:"completed_at,omitempty" example:"1795540389000"`
	Error           string  `json:"error,omitempty"`
}

// UploadAuditResultDto 图片审核结果（service.AuditResult 的对外投影，6 字段）。
//
// 字段名逐字对齐 internal/service/audit_service.go 的 AuditResult json tag
// （该结构被原样序列化进 uploads.audit_result jsonb 列）。
type UploadAuditResultDto struct {
	Passed     bool    `json:"passed" example:"true"`
	Action     string  `json:"action" example:"pass"`
	Label      string  `json:"label"`
	Reason     string  `json:"reason" example:"违规内容"`
	Score      float64 `json:"score" example:"0"`
	DetailJSON string  `json:"detail_json"`
}

// UploadDto 上传文件对外视图（infraFormatUpload 的 22 个键）。
//
// 用于：GET /upload（列表项）、GET /upload/info/{id}、POST /upload/file、
// POST /upload/avatar、POST /upload/confirm。
//
// 注意 userId：model 层是 *string（区分「游客上传」的 SQL NULL），此处按
// docs/21 转成值类型 —— 空时 ""，不是 null。前端判断游客上传用 `!userId`。
type UploadDto struct {
	ID           string `json:"id" example:"64b59ed4-1a2b-4c3d-8e9f-0123456789ab"`
	Hash         string `json:"hash" example:"e3b0c44298fc1c149afbf4c8996fb924"`
	OriginalName string `json:"original_name" example:"photo.jpg"`
	Storage      string `json:"storage" example:"local"`
	Filename     string `json:"filename" example:"9f8c7b6a5d4e3f2a1b0c.jpg"`
	Path         string `json:"path" example:"uploads/2026/11/25/9f8c7b6a5d4e3f2a1b0c.jpg"`
	URL          string `json:"url" example:"http://127.0.0.1:4011/uploads/2026/11/25/9f8c7b6a5d4e3f2a1b0c.jpg"`
	Size         int64  `json:"size" example:"1572864"`
	MimeType     string `json:"mime_type" example:"image/jpeg"`

	ReferenceCount int `json:"reference_count" example:"1"`

	Processed   bool `json:"processed" example:"true"`
	Watermarked bool `json:"watermarked" example:"true"`

	VideoCompressionStatus string `json:"video_compression_status" example:"completed"`
	AuditStatus            string `json:"audit_status" example:"approved"`
	Scene                  string `json:"scene" example:"image"`
	UserID                 string `json:"user_id" example:"64b59ed4-1a2b-4c3d-8e9f-0123456789ab"`

	CreatedAt string `json:"created_at" format:"date-time" example:"2026-11-25T10:00:00Z"`
	UpdatedAt string `json:"updated_at" format:"date-time" example:"2026-11-25T10:00:05Z"`

	// ---- 数组字段：空时 []（去掉 omitempty，组装时必须 make）----
	Thumbnails []UploadThumbnailDto `json:"thumbnails"`

	// ---- 对象字段：空时整个字段不传（jsonb 列无值时是 JSON null）----
	Original            *UploadOriginalDto    `json:"original,omitempty"`
	VideoCompressionJob *UploadVideoJobDto    `json:"video_compression_job,omitempty"`
	AuditResult         *UploadAuditResultDto `json:"audit_result,omitempty"`
}

// ---------------------------------------------------------------------------
// 上传配置（GET /upload/config）
// ---------------------------------------------------------------------------

// UploadConfigDto 上传限制配置（GetUploadConfig 的 8 段）。
//
// 供前端预压缩用：前端拿到的限制必须等于后端实际执行值（同源读取层保证）。
type UploadConfigDto struct {
	Storage          UploadStorageDto         `json:"storage"`
	Compression      UploadCompressionDto     `json:"compression"`
	Limits           UploadLimitsDto          `json:"limits"`
	AllowedMimeTypes map[string][]string      `json:"allowed_mime_types"`
	ImageProcessing  UploadImageProcessingDto `json:"image_processing"`
	Watermark        UploadWatermarkDto       `json:"watermark"`
	VideoProcessing  UploadVideoProcessingDto `json:"video_processing"`
	Queue            UploadQueueDto           `json:"queue"`
}

// UploadStorageDto 存储配置（driver 保持 env，运行期不可改）。
//
// S3 是**指针 + omitempty**：driver != "s3" 时整个 s3 字段不传。
// 这就是 docs/21 里「空对象不传」的落地 —— 改动前该字段是字面量 null
// （gin.H 里塞了 interface{} 的 nil，序列化成 null）。
type UploadStorageDto struct {
	Type string             `json:"type" example:"local"`
	S3   *UploadS3ConfigDto `json:"s3,omitempty"`
}

// UploadS3ConfigDto S3 连接信息（driver=s3 时才出现）。
//
// 五项（endpoint/bucket/region/useSSL/forcePathStyle）故意不读 DB：
// minio client 启动期初始化，改了必须重启。只有 cdnDomain 允许 DB 优先。
type UploadS3ConfigDto struct {
	Region         string `json:"region" example:"us-east-1"`
	Bucket         string `json:"bucket" example:"picart"`
	Endpoint       string `json:"endpoint" example:"minio.example.com:9000"`
	CDNDomain      string `json:"cdn_domain" example:"https://cdn.example.com"`
	ForcePathStyle bool   `json:"force_path_style" example:"true"`
	Scheme         string `json:"scheme" example:"https"`
}

// UploadCompressionDto 前端预压缩参数。
type UploadCompressionDto struct {
	Image UploadCompressionImageDto `json:"image"`
	Video UploadCompressionVideoDto `json:"video"`
}

// UploadCompressionImageDto 图片预压缩参数。
type UploadCompressionImageDto struct {
	MaxWidth                 int      `json:"max_width" example:"1920"`
	Quality                  int      `json:"quality" example:"75"`
	Format                   string   `json:"format" example:"webp"`
	PreserveAnimation        bool     `json:"preserve_animation" example:"true"`
	SkipPrecompressMimeTypes []string `json:"skip_precompress_mime_types"`
}

// UploadCompressionVideoDto 视频预压缩参数。
type UploadCompressionVideoDto struct {
	Enabled   bool `json:"enabled" example:"true"`
	MaxWidth  int  `json:"max_width" example:"1920"`
	MaxHeight int  `json:"max_height" example:"1080"`
	CRF       int  `json:"crf" example:"23"`
}

// UploadLimitsDto 上传限制（maxFileCount + 四类大小的 mb/bytes 同源对）。
type UploadLimitsDto struct {
	MaxSize      UploadSizeLimitsDto `json:"max_size"`
	MaxFileCount int                 `json:"max_file_count" example:"10"`
}

// UploadSizeLimitsDto 四类文件的大小上限。
type UploadSizeLimitsDto struct {
	Image UploadSizeLimitDto `json:"image"`
	Video UploadSizeLimitDto `json:"video"`
	Audio UploadSizeLimitDto `json:"audio"`
	Other UploadSizeLimitDto `json:"other"`
}

// UploadSizeLimitDto 单类大小的 mb 与 bytes（两值必须同源，避免并发改配置时不一致）。
type UploadSizeLimitDto struct {
	MB    int   `json:"mb" example:"20"`
	Bytes int64 `json:"bytes" example:"20971520"`
}

// UploadImageProcessingDto 服务端图片处理参数（对齐原 image-processor）。
type UploadImageProcessingDto struct {
	CompressionEnabled bool                  `json:"compression_enabled" example:"true"`
	Format             string                `json:"format" example:"webp"`
	Quality            int                   `json:"quality" example:"85"`
	MaxWidth           int                   `json:"max_width" example:"3840"`
	MaxHeight          int                   `json:"max_height" example:"2160"`
	KeepOriginal       bool                  `json:"keep_original" example:"true"`
	Animated           UploadAnimatedOptsDto `json:"animated"`
}

// UploadAnimatedOptsDto 动图处理选项。
type UploadAnimatedOptsDto struct {
	StaticThumb            bool `json:"static_thumb" example:"true"`
	OriginalKeepsAnimation bool `json:"original_keeps_animation" example:"true"`
}

// UploadWatermarkDto 水印参数（与 watermark.go 的 watermarkOptions 同源）。
//
// # ⚠️ 默认行为：所有图片一律打「全屏平铺」水印
//
// **不传任何参数 = 满屏水印**。要「不打水印」或「只在边角打一个」，
// 必须由管理员**显式改配置**（PATCH /config/group/upload），没有隐式关闭的路径。
//
// | 想要的效果 | 必须显式设置 |
// |---|---|
// | 满屏斜向平铺（**默认**） | 什么都不用做；或 type=1 |
// | 只在某个角打一个 | type=2 **且** location=1~9 |
// | 完全不加水印 | enabled=false |
// | 某类上传不加水印 | skip_scenes 里加该 scene（avatar 已默认豁免） |
//
// # 这些字段是「服务端当前配置的只读快照」，不是上传入参
//
// 上传接口（POST /upload/file 等）**不接受**水印参数 ——
// 客户端传了也会被忽略。水印完全由服务端 config 表决定，
// 本 DTO 只是 GET /upload/config 把当前生效值告诉前端，便于展示与排障。
// 想改行为走 PATCH /config/group/upload（管理端权限）。
type UploadWatermarkDto struct {
	// Enabled 水印总开关（config 键 upload_watermark_enabled）。
	// **默认 true**：要完全不加水印必须显式设为 false。
	Enabled bool `json:"enabled" example:"true"`
	// TextTemplate 水印文案模板（config 键 upload_watermark_text_template）。
	// 占位符：{nickname} 上传者昵称、{username} 用户名、{site} 站点名。
	TextTemplate string `json:"text_template" example:"©{nickname}"`
	// Opacity 不透明度 0~1（config 键 upload_watermark_opacity_percent 除以 100）。
	// 默认 0.16 —— 淡到不干扰看图，但截图外传时仍能追溯来源。
	Opacity float64 `json:"opacity" example:"0.16"`
	// Type 水印形态：**1=全屏平铺（默认，斜向铺满整图）**，2=单点定位（边角）。
	//
	// 默认值是 1 —— 不配置就是满屏水印，防裁剪、防局部盗用。
	// 想要「只在右下角打一个」这种轻量水印，必须**显式**设 type=2 并给 location。
	Type int `json:"type" example:"1"`
	// Location 单点定位的九宫格位置（**仅 type=2 生效**，type=1 时忽略）：
	//   1 左上  2 上中  3 右上
	//   4 中左  5 中中  6 中右
	//   7 左下  8 下中  9 右下
	// 默认 9（右下）。注意：改这个值**不会**让满屏水印变成边角水印，
	// 必须同时把 type 显式设为 2。
	Location int `json:"location" example:"9"`
	// Position 【已废弃】旧字符串位置，type/location 生效后被忽略；仅为兼容旧前端保留。
	Position string `json:"position" example:"bottom-right"`
	// SkipScenes 不加水印的上传场景（固定含 avatar：头像不加水印）。
	// 这是「按场景豁免」的唯一途径 —— 想让某类上传不打水印，把它的 scene 加进来。
	SkipScenes []string `json:"skip_scenes"`
}

// UploadVideoProcessingDto 服务端视频压缩参数。
type UploadVideoProcessingDto struct {
	CompressionEnabled bool   `json:"compression_enabled" example:"true"`
	Preset             string `json:"preset" example:"medium"`
	CRF                int    `json:"crf" example:"23"`
	MaxWidth           int    `json:"max_width" example:"1920"`
	MaxHeight          int    `json:"max_height" example:"1080"`
	VideoBitrate       string `json:"video_bitrate" example:"5000k"`
	AudioBitrate       string `json:"audio_bitrate" example:"128k"`
	MinCompressSize    int    `json:"min_compress_size" example:"10"`
}

// UploadQueueDto 队列名（前端排障用：后台任务进哪个队列）。
type UploadQueueDto struct {
	VideoCompression string `json:"video_compression" example:"video:compression"`
	TaskType         string `json:"task_type" example:"video:compress"`
}

// ---------------------------------------------------------------------------
// S3 直传（请求 + 响应）
// ---------------------------------------------------------------------------

// PresignRequest 申请预签名 PUT URL（三个字段全部必填）。
type PresignRequest struct {
	Filename    string `json:"filename" binding:"required" example:"photo.jpg"`
	ContentType string `json:"content_type" binding:"required" example:"image/jpeg"`
	Size        int64  `json:"size" binding:"required" example:"1572864"`
}

// PresignResultDto 预签名结果（service.S3Presign，4 字段）。
type PresignResultDto struct {
	UploadURL string `json:"upload_url" example:"https://minio.example.com/picart/uploads/...&X-Amz-Signature=..."`
	AccessURL string `json:"access_url" example:"https://cdn.example.com/uploads/2026/11/25/a.jpg"`
	Key       string `json:"key" example:"uploads/2026/11/25/a.jpg"`
	ExpiresIn int    `json:"expires_in" example:"3600"`
}

// ConfirmUploadRequest 确认直传完成（service.S3Confirm，7 字段）。
//
// 前 5 个必填（key/url/originalName/mimeType/size），hash 与 scene 可选。
// 请求体的可选字段按 docs/21 §四 例外保留「不传 = 不改」语义。
type ConfirmUploadRequest struct {
	Key          string `json:"key" binding:"required" example:"uploads/2026/11/25/a.jpg"`
	URL          string `json:"url" binding:"required" example:"https://cdn.example.com/uploads/2026/11/25/a.jpg"`
	OriginalName string `json:"original_name" binding:"required" example:"photo.jpg"`
	MimeType     string `json:"mime_type" binding:"required" example:"image/jpeg"`
	Size         int64  `json:"size" binding:"required" example:"1572864"`
	Hash         string `json:"hash" example:"e3b0c44298fc1c149afbf4c8996fb924"`
	Scene        string `json:"scene" example:"image"`
}

// ---------------------------------------------------------------------------
// 迁移补偿（管理端）
// ---------------------------------------------------------------------------

// MigrationStatsDto 压缩处理统计（service.MigrationStatsResult，8 字段）。
type MigrationStatsDto struct {
	Total          int64  `json:"total" example:"128"`
	Images         int64  `json:"images" example:"120"`
	Processed      int64  `json:"processed" example:"118"`
	Unprocessed    int64  `json:"unprocessed" example:"2"`
	WithThumbnails int64  `json:"with_thumbnails" example:"118"`
	WithOriginal   int64  `json:"with_original" example:"118"`
	Watermarked    int64  `json:"watermarked" example:"110"`
	ProcessedPct   string `json:"processed_percent" example:"98.33"`
}

// MigrationProcessRequest 批量处理未压缩图片的请求体（query 同名参数并存，body 优先）。
type MigrationProcessRequest struct {
	Limit  *int  `json:"limit" example:"100"`
	DryRun *bool `json:"dry_run" example:"false"`
}

// MigrationProcessResultDto 批量处理结果（service.MigrationProcessResult，6 字段）。
type MigrationProcessResultDto struct {
	Total     int      `json:"total" example:"100"`
	Processed int      `json:"processed" example:"95"`
	Failed    int      `json:"failed" example:"3"`
	Skipped   int      `json:"skipped" example:"2"`
	DryRun    bool     `json:"dry_run" example:"false"`
	Errors    []string `json:"errors"`
}

// MigrationFillResultDto 元数据补齐结果（service.MigrationFillResult，4 字段）。
type MigrationFillResultDto struct {
	Total  int      `json:"total" example:"100"`
	Filled int      `json:"filled" example:"98"`
	Failed int      `json:"failed" example:"2"`
	Errors []string `json:"errors"`
}

// DeletedDto 删除类动作的统一 data（{"deleted":true}）。
//
// 不只 upload 域在用（emoji/decoration 的删除端点同形），此处定义一次供
// 三个域复用 —— 这正是 DTO 复用的价值（docs/18 §三）。
type DeletedDto struct {
	Deleted bool `json:"deleted" example:"true"`
}
