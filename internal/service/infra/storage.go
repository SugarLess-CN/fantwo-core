// 基础设施域：存储驱动（local 磁盘 / S3 兼容对象存储）与文件服务。
//
// 设计对齐原仓库 upload.service + s3-presign.service：
//   - driver=local：文件写 config.storage.local_dir（默认 ./uploads），URL 拼请求域名或 cdn.base_url；
//   - driver=s3：minio-go 流式 PutObject，URL 拼 cdn.base_url / endpoint+bucket；
//   - S3 直传（presign/confirm）：预签名 PUT URL + 完成确认建库记录；
//   - 文件去重：hash（sha256，metadata 可传入前端预计算的 hash）唯一索引；
//   - 图片：缩略图 imaging（运行时探测 libvips，无则降级 imaging，见 image.go）；
//   - 视频：提交 asynq video-compression 队列（handler 侧只入队，worker 另行接入）。
package infra

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/config"
	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/filecheck"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/queue"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/minio/minio-go/v7"
	miniocred "github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

// 场景（对齐原 scene 枚举）。
const (
	SceneAvatar = "avatar"
	SceneImage  = "image"
	SceneOther  = "other"
)

// 默认上传限制（MB，对齐 upload-limit.util DEFAULT_*）。
const (
	DefaultMaxImageMB = 20
	DefaultMaxVideoMB = 500
	DefaultMaxAudioMB = 50
	DefaultMaxOtherMB = 100
	DefaultMaxCount   = 10
)

// 预签名有效期（秒，对齐 S3_PRESIGN_EXPIRES=300）。
const PresignExpires = 300

// 魔数嗅探读取的头部字节数。
const sniffSize = 64

// S3Presign PUT 预签名响应（对齐 PresignedUrlResponseDto）。
type S3Presign struct {
	UploadURL string `json:"upload_url"`
	AccessURL string `json:"access_url"`
	Key       string `json:"key"`
	ExpiresIn int    `json:"expires_in"`
}

// S3Confirm S3 直传确认请求体（对齐 /upload/confirm）。
type S3Confirm struct {
	Key          string `json:"key" binding:"required"`
	URL          string `json:"url" binding:"required"`
	OriginalName string `json:"original_name" binding:"required"`
	MimeType     string `json:"mime_type" binding:"required"`
	Size         int64  `json:"size" binding:"required"`
	Hash         string `json:"hash"`
	Scene        string `json:"scene"`
}

// Infra 基础设施域服务聚合（存储 + 上传文件表读写）。
type Infra struct {
	db     *gorm.DB
	cfg    *config.InfraConfig
	rdb    *redis.Client
	client *minio.Client // driver=s3 时非 nil
	// cfgSvc 配置服务（水印参数等运行期可调项）；nil 时用 InfraConfig 默认值
	cfgSvc *ConfigService
}

// New 构建基础设施域服务。
// db 可为 nil（降级启动，上传端点返回 503）；driver=s3 且配置齐全时初始化 minio 客户端。
func New(db *gorm.DB, cfg *config.InfraConfig) *Infra {
	f := &Infra{db: db, cfg: cfg}
	if cfg.Storage.Driver == "s3" {
		client, err := minio.New(cfg.S3.Endpoint, &minio.Options{
			Creds:  miniocred.NewStaticV4(cfg.S3.AccessKey, cfg.S3.SecretKey, ""),
			Secure: cfg.S3.UseSSL,
			Region: cfg.S3.Region,
		})
		if err == nil {
			f.client = client
		}
		// 初始化失败保持 client=nil，上传时按 local 不可用报 503，不在启动期 panic。
	}
	return f
}

// WithRedis 注入 Redis（敏感词缓存失效等用）。
func (f *Infra) WithRedis(r *redis.Client) *Infra { f.rdb = r; return f }

// WithConfigService 注入配置服务（水印模板/位置/透明度等运行期参数来源）。
func (f *Infra) WithConfigService(cs *ConfigService) *Infra { f.cfgSvc = cs; return f }

// ---------- 上传主流程 ----------

// UploadRequest multipart 上传请求（/upload/file 与 /upload/avatar 共用）。
type UploadRequest struct {
	Files    []*multipart.FileHeader
	Metadata []UploadMetaItem // 前端预计算 hash（对齐 metadata JSON 数组）
	Scene    string           // avatar / image / other；avatar 不加水印
	// Watermark 请求级水印覆盖（T-53）。nil 或全空 = 沿用后台默认。
	// 仅对需要水印的场景有意义；scene=avatar 时被场景硬约束忽略。
	Watermark *WatermarkOverride
}

// UploadMetaItem metadata 数组元素（对齐 [{hash, name}]）。
type UploadMetaItem struct {
	Hash string `json:"hash"`
	Name string `json:"name"`
}

// HandleUpload 上传入口（scene 固定为 avatar 时无水印）。
// 返回 model.Upload 列表（service 已将 jsonb 列组装为结构化字段）。
// HandleUpload 上传入口。scene=avatar 时无水印（场景硬约束，覆盖也救不回来）。
//
// wm 为请求级水印覆盖，nil 表示沿用后台默认；详见 WatermarkOverride。
func (f *Infra) HandleUpload(files []*multipart.FileHeader, metadata []UploadMetaItem, scene, userID string, wm ...*WatermarkOverride) ([]model.Upload, error) {
	var ov *WatermarkOverride
	if len(wm) > 0 {
		ov = wm[0]
	}
	if e := ov.Validate(); e != nil {
		return nil, e
	}
	if len(files) == 0 {
		return nil, errcode.ErrBadRequest.WithKey(i18n.UploadNoFile)
	}
	// 单次文件数上限：env 兜底 + DB 优先（upload_max_file_count）
	maxCount := f.uploadMaxFileCount()
	if len(files) > maxCount {
		return nil, errcode.ErrBadRequest.WithKeyf(i18n.UploadTooManyFiles, maxCount)
	}
	if scene != "" && scene != SceneAvatar && scene != SceneImage && scene != SceneOther {
		return nil, errcode.ErrBadRequest.WithKeyf(i18n.UploadSceneInvalid, "avatar/image/other")
	}

	uploads := make([]model.Upload, 0, len(files))
	for i, fh := range files {
		up, err := f.uploadOne(fh, metaAt(metadata, i), scene, userID, ov)
		if err != nil {
			return nil, err
		}
		uploads = append(uploads, *up)
	}
	// 本地图片：同步并行处理（水印 + 缩略图 + 原图元数据），
	// 让上传响应直接带回处理后的 size / thumbnails / watermarked，
	// 前端一次拿到完整数据，无需再轮询 /upload/info。
	//
	// 并发上限 3：单张 20MB 图处理约百毫秒级，串行 10 张会明显拖慢上传响应。
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i := range uploads {
		up := &uploads[i]
		if up.Storage != model.UploadStorageLocal || !filecheck.IsProcessableImage(up.MimeType) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(item *model.Upload) {
			defer wg.Done()
			defer func() { <-sem }()
			f.processImageThumbnails(item)
		}(up)
	}
	wg.Wait()

	// URL 补全：主图、缩略图、original 三处都要 —— 漏掉缩略图会让前端拿到
	// 相对路径 `/uploads/...`（原先只在主图上做，实测踩到）。
	for i := range uploads {
		f.absolutizeUpload(&uploads[i])
	}
	// 回读：把异步/同步处理写入的 size / thumbnails / original / watermarked 带回响应
	for i := range uploads {
		if fresh, err := f.GetFileInfo(uploads[i].ID); err == nil {
			uploads[i] = *fresh
			f.absolutizeUpload(&uploads[i])
		}
	}
	return uploads, nil
}

// absolutizeUpload 把一条上传记录里**所有**对外 URL 补成绝对地址。
//
// 覆盖三处（历史上只处理了第一处，导致缩略图返回相对路径）：
//
//	· URL          主图
//	· Thumbnails[] 四档缩略图（存库时是相对路径）
//	· Original     保留原图（keepOriginal 场景）
func (f *Infra) absolutizeUpload(up *model.Upload) {
	up.URL = f.absolutizeURL(up.URL)

	if up.ThumbsJSON != "" && up.ThumbsJSON != "null" {
		var thumbs []model.UploadThumbnail
		if json.Unmarshal([]byte(up.ThumbsJSON), &thumbs) == nil {
			for i := range thumbs {
				thumbs[i].URL = f.absolutizeURL(thumbs[i].URL)
			}
			if b, err := json.Marshal(thumbs); err == nil {
				up.ThumbsJSON = string(b)
			}
		}
	}

	if up.OriginalJSON != "" && up.OriginalJSON != "null" {
		var orig model.UploadOriginal
		if json.Unmarshal([]byte(up.OriginalJSON), &orig) == nil {
			orig.URL = f.absolutizeURL(orig.URL)
			if b, err := json.Marshal(orig); err == nil {
				up.OriginalJSON = string(b)
			}
		}
	}
}

// uploadOne 处理单个文件：校验 → hash 去重 → 落盘/上 S3 → 建记录 → 异步处理。
//
// 水印：原实现由 watermark.service 在压缩阶段叠加（avatar 场景跳过）。
// Go 侧暂未落绘制（需要中文字体资源，见汇报的遗留项）；此处保留 scene 判定入口，
// 接入时在 processImageThumbnails 前设置 up.Watermarked 并绘制即可。
func (f *Infra) uploadOne(fh *multipart.FileHeader, meta UploadMetaItem, scene, userID string, ov *WatermarkOverride) (*model.Upload, error) {
	if ov == nil {
		ov = &WatermarkOverride{} // 统一成非 nil，下游不必到处判空
	}
	wmSig := ov.Signature()
	if wmSig == "D" {
		wmSig = "" // 「沿用默认」归一成空串：与存量记录/文件路径兼容
	}
	// 1) 大小限制
	if err := f.checkSize(fh.Size, fh.Header.Get("Content-Type")); err != nil {
		return nil, err
	}
	// 2) MIME 白名单 + 魔数校验
	if err := f.checkMagic(fh); err != nil {
		return nil, err
	}

	// 3) 去重标识：优先前端预计算 hash（省一次读盘），否则后端 sha256
	ident := meta.Hash
	if ident == "" {
		h, err := fileHash(fh)
		if err != nil {
			return nil, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "hash calculation")
		}
		ident = h
	}

	// 3.5) scene 归一化 —— 必须在去重判定**之前**做。
	//
	// 去重是按 (hash, scene) 复合判定的（见下面的说明），空 scene 若不是
	// 提前归一化成 image，会比不上任何已有记录，导致去重静默失效。
	scene = orDefaultStr(scene, SceneImage)

	// 4) hash 命中即复用（引用计数 +1），不再落盘。
	//
	// ⚠️ **必须带上 scene**（2026-11-28 用户报障修复）：
	// 此前只按 hash 查，导致同一张图先传 /upload/file（加水印）再传
	// /upload/avatar（不加）时，第二次直接复用第一次的记录 ——
	// 头像拿到了带水印的图，两个接口的产物串了。
	// 现在 (hash, scene) 作为去重键：不同场景各自独立存一份。
	//
	// 代价是同一张图在不同场景下会存多份（占用翻倍），
	// 这是**故意接受的**：水印图与无水印图本就是不同产物，混用是功能错误。
	// 去重键含水印签名：同一张图「不加印」与「右下角加印」是两个产物，不能互相复用
	// （与上面 scene 进键的理由完全相同）。签名为 D（沿用默认）时保持与旧数据兼容 ——
	// 旧记录 watermark_sig 为空串，所以 D 也归一成空串去查。
	existing, err := f.findByHash(ident, scene, wmSig)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		if err := f.db.Model(&model.Upload{}).Where("id = ?", existing.ID).
			UpdateColumn("reference_count", gorm.Expr("reference_count + 1")).Error; err != nil {
			return nil, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "reference count update")
		}
		return existing, nil
	}

	// 5) 存储文件
	storage := f.cfg.Storage.Driver
	now := time.Now()
	// 相对键：<年>/<月>/<日>/<hash前2>/<hash次2>[-wm<签名短哈希>]<ext>，与上传场景无关
	//
	// ⚠️ 水印签名必须进文件名（T-53 真机踩到的第二个坑）：
	// 同一张图按不同水印参数上传是不同产物，但它们 hash 相同。文件名只按 hash 生成的话，
	// 第二次上传会**覆盖第一次的物理文件** —— 库里四条记录指向同一个文件，
	// 「不加印」的那条拿到的也是最后一次上传的水印图。
	//
	// 签名为空（沿用默认）时**不加后缀**，与加此逻辑之前的所有存量文件路径保持一致；
	// 只有显式覆盖才生成带后缀的新文件。
	rel := fmt.Sprintf("%s/%s/%s/%s", now.Format("2006/01/02"), ident[:2], ident[2:4], ident)
	if wmSig != "" && wmSig != "D" {
		sum := sha256.Sum256([]byte(wmSig))
		rel += "-wm" + hex.EncodeToString(sum[:4])
	}
	rel += filepath.Ext(fh.Filename)
	// 本地：直接落在 storage.local_dir 下；S3：对象键加 uploads/ 前缀（桶内目录惯例）
	filename := rel

	var (
		storedPath string
		fileURL    string
	)
	switch storage {
	case model.UploadStorageS3:
		key := "uploads/" + filename
		if err := f.putS3(fh, key); err != nil {
			return nil, err
		}
		storedPath = key
		fileURL = f.s3AccessURL(key)
	default: // local
		// 本地根目录：env 兜底 + DB 优先（storage_local_dir）；不再回写 f.cfg 避免并发写共享配置
		localDir := f.localDirRoot()
		storedPath = filepath.Join(localDir, filename)
		if err := os.MkdirAll(filepath.Dir(storedPath), 0o755); err != nil {
			return nil, errcode.ErrInternal.WithKeyf(i18n.UploadSaveFailed, err)
		}
		if err := saveMultipart(fh, storedPath); err != nil {
			return nil, errcode.ErrInternal.WithKeyf(i18n.UploadSaveFailed, err)
		}
		fileURL = f.localURL(storedPath)
	}

	// 6) 建记录
	up := &model.Upload{
		Hash:                   ident,
		OriginalName:           filepath.Base(fh.Filename),
		Storage:                storage,
		Filename:               filepath.Base(filename),
		Path:                   storedPath,
		URL:                    fileURL,
		Size:                   fh.Size,
		MimeType:               filecheck.NormalizeMime(fh.Header.Get("Content-Type")),
		ReferenceCount:         1,
		Scene:                  scene,
		UserID:                 nullableID(userID),
		Processed:              false,
		Watermarked:            false,
		WatermarkSig:           wmSig,
		WatermarkOverrideJSON:  encodeWatermarkOverride(ov),
		AuditStatus:            model.UploadAuditPending,
		VideoCompressionStatus: model.VideoCompressionPending,
	}
	if filecheck.IsProcessableImage(up.MimeType) {
		up.Processed = false // 图片走异步压缩（thumbnail 生成），完成前保持未处理
	}
	if err := f.db.Create(up).Error; err != nil {
		// 落库失败：回滚已写盘文件，避免孤儿文件
		_ = f.removeStored(storage, storedPath)
		return nil, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "save upload record")
	}

	// 7) 异步处理（不阻塞响应）
	f.dispatchAsync(up)
	return up, nil
}

// dispatchAsync 图片压缩与视频压缩队列投递（go routine，错误仅日志）。
func (f *Infra) dispatchAsync(up *model.Upload) {
	switch {
	case filecheck.IsProcessableImage(up.MimeType):
		// 本地图片由 HandleUpload 同步并行处理（见下），这里只处理 S3（需先下载）
		if up.Storage == model.UploadStorageS3 {
			go f.processS3Image(up)
		}
	case filecheck.Kind(up.MimeType) == filecheck.KindVideo:
		go f.enqueueVideoCompression(up)
	}
}

// enqueueVideoCompression 提交 asynq video-compression 任务（对齐原 videoCompressionQueue）。
//
// 队列名与任务类型复用 internal/queue 常量（QueueVideoCompression / TypeVideoCompression），
// 任务负载约定 {"upload_id","path","storage"}，由 worker（队列批次注册的
// TypeVideoCompression 处理器）消费；重试 5 次、超时 5 分钟对齐原 Bull 全局配置。
//
// Redis 不可用时静默跳过（对齐原实现 catch 后 warn 的降级语义），不影响上传响应。
func (f *Infra) enqueueVideoCompression(up *model.Upload) {
	if f.rdb == nil {
		return
	}
	payload, err := json.Marshal(map[string]string{
		"upload_id": up.ID,
		"path":      up.Path,
		"storage":   up.Storage,
		"mime_type": up.MimeType,
	})
	if err != nil {
		return
	}
	opt := f.rdb.Options()
	client := asynq.NewClient(asynq.RedisClientOpt{
		Addr:     opt.Addr,
		Password: opt.Password,
		DB:       opt.DB,
	})
	defer client.Close()

	task := asynq.NewTask(queue.TypeVideoCompression, payload)
	_, err = client.Enqueue(task,
		asynq.Queue(queue.QueueVideoCompression),
		asynq.MaxRetry(5),
		asynq.Timeout(5*time.Minute),
	)
	if err != nil || f.db == nil {
		return
	}
	// 入队成功：标记 pending（worker 取到后改 processing，完成后改 completed/failed）
	_ = f.db.Model(&model.Upload{}).Where("id = ?", up.ID).
		Update("video_compression_status", model.VideoCompressionPending).Error
}

// processImageThumbnails 本地图片后处理：水印 + 缩略图 + 原图元数据，回写记录。
//
// 语义对齐原仓库 upload.service.ts:332-373（srcUpload 的处理分支）：
//
//   - 压缩关 + 水印不要 → **跳过整个后处理**（不重新编码、不生成缩略图），只把
//     processed 置 true 表明「已决最终态」，审核照常由 handler 侧发起；
//   - 压缩关 + 水印要   → **只打水印**（水印必然重新编码主文件），不生成缩略图；
//   - 压缩开            → 水印（如需）+ 按 thumbnail_specs 生成缩略图。
//
// 压缩开关系 upload_compression_enabled（env 兜底 + DB 优先，见 compressionEnabled）；
// 水印是否需要沿用 watermarkOptions 的既有判定（开关 + 场景排除 + 模板替换后非空）。
//
// 写入字段：thumbnails / original / size / watermarked / processed。
// 失败只记日志不冒泡：上传响应已经返回，异步处理失败不影响主流程。
func (f *Infra) processImageThumbnails(up *model.Upload) {
	if f.db == nil || up.Storage != model.UploadStorageLocal {
		return // S3 图片走「下载-压缩-回传」流程，见 s3_image.go
	}
	compression := f.compressionEnabled()
	wmOpt, needWatermark := f.watermarkOptionsWith(up, decodeWatermarkOverride(up.WatermarkOverrideJSON))

	// ① 压缩关 + 水印不要：整体跳过。
	// processed 置 true 而非留 false —— processed 是「该图已决最终态」的补偿标记，
	// migration.go 按 processed=false 拣选补处理，留 false 会被反复挑中重跑。
	if !compression && !needWatermark {
		_ = f.db.Model(&model.Upload{}).Where("id = ?", up.ID).
			Update("processed", true).Error
		return
	}

	updates := map[string]interface{}{"processed": true}

	// ② 水印：独立于压缩判定；avatar 场景已由 watermarkOptions 排除。
	// 先备份无水印原图再覆盖主文件（对齐原 watermark.service）。
	origPath, origURL, origSize := up.Path, up.URL, up.Size
	if needWatermark {
		if backup, werr := f.applyWatermarkToFile(up.Path, wmOpt); werr == nil {
			updates["watermarked"] = true
			if backup != "" {
				origPath = backup
				origURL = f.localURL(backup)
				origSize = fileSizeOf(backup)
			}
			// 水印后主文件尺寸变化：size 同步为处理后实际字节数
			//（original.size 保留原图大小，两者口径分开，前端按需取）
			if newSize := fileSizeOf(up.Path); newSize > 0 {
				updates["size"] = newSize
				up.Size = newSize
			}
		}
	}

	// 原图元数据（宽高），供前端预留占位与瀑布流布局。
	// 放在缩略图之前：压缩关闭时不做缩略图，但前端仍需要原图宽高排版。
	if w, h, err := imageSize(origPath); err == nil {
		if payload, err := json.Marshal(model.UploadOriginal{
			URL: origURL, Path: origPath, Size: origSize, Width: w, Height: h,
		}); err == nil {
			updates["original"] = string(payload)
		}
	}

	// ③ 缩略图：仅压缩开启时生成（对齐原实现的 if (compressionEnabled) 分支）。
	if compression {
		thumbs, err := f.ensureThumbnails(up)
		if err == nil && len(thumbs) > 0 {
			if payload, merr := json.Marshal(thumbs); merr == nil {
				updates["thumbnails"] = string(payload)
			}
		}
	}
	_ = f.db.Model(&model.Upload{}).Where("id = ?", up.ID).Updates(updates).Error
}

// ensureThumbnails 生成缩略图并写回 thumbnails jsonb。
// 返回缩略图列表；无 libvips 环境时 imaging 已能覆盖 png/jpg/gif/tiff/bmp/webp(解码)。
func (f *Infra) ensureThumbnails(up *model.Upload) ([]model.UploadThumbnail, error) {
	if up.Storage != model.UploadStorageLocal {
		return nil, errors.New("仅本地存储支持缩略图生成")
	}
	specs := f.thumbnailSpecs()
	// 像素处理在 image.go 中（imaging 实现，无 libvips 依赖）。
	return f.makeThumbnails(up.Path, specs)
}

// ---------- 校验 ----------

// checkSize 按类型校验大小（对齐 resolveUploadMaxSizeBytes）。
//
// 上限来源与 /upload/config 展示同源（uploadLimitMB：env 兜底 + DB 优先），
// 保证「前端看到的限制」与「后端实际拒绝的阈值」永远一致。
func (f *Infra) checkSize(size int64, mimeType string) error {
	kind := filecheck.Kind(mimeType)
	key := model.ConfigKeyUploadMaxOtherSize
	envMB, defMB := f.cfg.Upload.MaxOtherMB, DefaultMaxOtherMB
	switch kind {
	case filecheck.KindImage:
		key, envMB, defMB = model.ConfigKeyUploadMaxImageSize, f.cfg.Upload.MaxImageMB, DefaultMaxImageMB
	case filecheck.KindVideo:
		key, envMB, defMB = model.ConfigKeyUploadMaxVideoSize, f.cfg.Upload.MaxVideoMB, DefaultMaxVideoMB
	case filecheck.KindAudio:
		key, envMB, defMB = model.ConfigKeyUploadMaxAudioSize, f.cfg.Upload.MaxAudioMB, DefaultMaxAudioMB
	}
	maxMB := f.uploadLimitMB(key, envMB, defMB)
	limit := int64(maxMB) * 1024 * 1024
	if size > limit {
		return errcode.ErrBadRequest.WithKeyf(i18n.UploadFileTooLarge, float64(size)/1024/1024, maxMB)
	}
	return nil
}

// checkMagic MIME 白名单 + 魔数校验（对齐 validateFileType）。
func (f *Infra) checkMagic(fh *multipart.FileHeader) error {
	declared := fh.Header.Get("Content-Type")
	if !filecheck.IsAllowedMime(declared) {
		return errcode.ErrBadRequest.WithKeyf(i18n.UploadTypeNotAllowed, declared)
	}
	file, err := fh.Open()
	if err != nil {
		return errcode.ErrBadRequest.WithKey(i18n.UploadReadFailed)
	}
	defer file.Close()
	head := make([]byte, sniffSize)
	n, _ := io.ReadFull(file, head)
	if _, verr := filecheck.Verify(declared, head[:n]); verr != nil {
		if errors.Is(verr, filecheck.ErrMimeMismatch) {
			return errcode.ErrBadRequest.WithKeyf(i18n.UploadMimeMismatch, declared)
		}
		if errors.Is(verr, filecheck.ErrMediaWithoutMagic) {
			return errcode.ErrBadRequest.WithKeyf(i18n.UploadInvalidContent, declared)
		}
		return errcode.ErrBadRequest.WithKeyf(i18n.CommonOperationFailed, "file verification")
	}
	// 嗅探不出格式：放行（对齐原 FileTypeUtil 宽松策略）
	return nil
}

// checkSizePresign 预签名直传的大小校验（对齐 validateFile）。
func (f *Infra) checkSizePresign(size int64, mimeType string) error {
	return f.checkSize(size, mimeType)
}

// ---------- 文件哈希 / multipart 落盘 ----------

// fileHash sha256 流式计算（对齐 calculateFileHashFromPath）。
func fileHash(fh *multipart.FileHeader) (string, error) {
	file, err := fh.Open()
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// saveMultipart multipart.FileHeader 落盘（流式，避免整文件进内存）。
func saveMultipart(fh *multipart.FileHeader, dst string) error {
	src, err := fh.Open()
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, src)
	return err
}

// metaAt 取 metadata 第 i 项（越界返回零值）。
func metaAt(meta []UploadMetaItem, i int) UploadMetaItem {
	if i < len(meta) {
		return meta[i]
	}
	return UploadMetaItem{}
}

// ---------- S3 ----------

// putS3 流式上传到 S3（对齐 uploadToS3：stream body，不整读内存）。
func (f *Infra) putS3(fh *multipart.FileHeader, key string) error {
	if f.client == nil {
		return errcode.ErrInternal.WithKey(i18n.CommonDependencyUnavailable)
	}
	src, err := fh.Open()
	if err != nil {
		return errcode.ErrBadRequest.WithKey(i18n.UploadReadFailed)
	}
	defer src.Close()
	contentType := filecheck.NormalizeMime(fh.Header.Get("Content-Type"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	_, putErr := f.client.PutObject(ctx, f.cfg.S3.Bucket, key, src, fh.Size,
		minio.PutObjectOptions{ContentType: contentType})
	if putErr != nil {
		return errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "S3 upload")
	}
	return nil
}

// localURL 本地存储文件的访问 URL（相对路径；有 cdn.base_url 时拼 CDN 前缀）。
//
// 无 CDN 时返回 /uploads/... 形式，由 handler 按请求域名补全为绝对地址
// （对齐原 getFileUrl 用请求 baseUrl 拼接的语义）。
// localURL 返回**纯相对路径**（如 2026/11/28/ab/cd/xxx.png），写入数据库 url 列。
//
// 用户 2026-11-28 指定：**库里只存相对路径，完整 URL 在出参时拼**。
// 所以这里不拼域名、不拼 /uploads/ 前缀、不拼 CDN —— 那些全交给 absolutizeUpload。
//
// 好处：换域名 / 换 CDN / 换存储驱动时，**不用刷库**，改配置即生效。
func (f *Infra) localURL(path string) string {
	rel := path
	// 本地根目录与写入同源（env 兜底 + DB 优先），否则改 DB 目录后 Rel 失败会拼出错误路径。
	if dir := f.localDirRoot(); dir != "" {
		if r, err := filepath.Rel(dir, path); err == nil {
			rel = r
		}
	}
	return strings.TrimPrefix(filepath.ToSlash(rel), "/")
}

// LocalDir 本地存储根目录（静态文件路由用；非本地驱动返回空串）。
func (f *Infra) LocalDir() string {
	if f.cfg.Storage.Driver != model.UploadStorageLocal {
		return ""
	}
	return f.localDirRoot()
}

// uploadURL 上传产物对外域名（用户 2026-11-28 指定的极简模型）。
//
// 只读配置 upload_url，**不回退 CDN、不回退请求 Host**。
// 出参一律 upload_url + "/uploads/" + 相对路径，local 和 s3 通用。
// 未配置时返回空串，absolutizeURL 会保留相对路径（开发环境可用）。
func (f *Infra) uploadURL() string {
	u := ""
	if f.cfgSvc != nil {
		u = f.cfgSvc.GetString(model.ConfigKeyUploadURL, "")
	}
	u = strings.TrimSpace(u)
	u = strings.TrimRight(u, "/")
	// 容错：误填了 /api/v1 后缀时清掉
	if strings.HasSuffix(u, "/api/v1") {
		u = strings.TrimSuffix(u, "/api/v1")
	}
	return u
}

// absolutizeURL 相对路径 → 完整 URL。
//
// 极简公式（用户 2026-11-28）：upload_url + "/uploads/" + 相对路径。
// 不看 CDN、不看请求 Host、不区分 local/s3 —— 统一走这一个公式。
// upload_url 未配置时返回带 /uploads/ 前缀的相对路径（开发环境可直接访问）。
// stripToRelPath 从**任意格式**的存量 URL 里提取出纯相对路径。
//
// 为什么要兼容这么多种形态（2026-11-28 用户要求兼容旧代码）：
// 历史上这个值经历过四代格式，库里同时存在：
//
//	① http://testend.cerylab.com/api/v1/uploads/2026/11/28/x.png   绝对 + 中间路径（最老）
//	② https://api.cerylab.com/uploads/2026/10/17/x.jpg            绝对（旧 JS 版域名）
//	③ /api/v1/uploads/2026/11/28/x.png                            根相对 + 中间路径
//	④ 2026/11/28/x.png                                            纯相对（新规范）
//
// 全部归一化成 ④，再由 absolutizeURL 用**当前配置的 upload_url** 重拼。
// 这样换域名、换 CDN、去掉 /api/v1 都不需要刷库。
func stripToRelPath(s string) string {
	if s == "" {
		return ""
	}
	// ① ② 绝对 URL：取 path 部分（丢掉 scheme://host）
	if i := strings.Index(s, "://"); i >= 0 {
		if j := strings.Index(s[i+3:], "/"); j >= 0 {
			s = s[i+3+j:]
		} else {
			return "" // 只有域名没有路径，无意义
		}
	}
	// 去掉查询串与锚点（S3 预签名 URL 会带 ?X-Amz-...）
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimPrefix(s, "/")
	// ③ 中间路径前缀（可能重复嵌套，循环剥干净）
	for {
		trimmed := false
		for _, p := range []string{"api/v1/uploads/", "uploads/"} {
			if strings.HasPrefix(s, p) {
				s = strings.TrimPrefix(s, p)
				trimmed = true
			}
		}
		if !trimmed {
			break
		}
	}
	return s
}

// absolutizeURL 出参 URL 的唯一构造点。
//
// 公式固定：upload_url + "/uploads/" + 纯相对路径。
// 入参可以是任意历史格式（见 stripToRelPath），都会先归一化成纯相对路径。
func (f *Infra) absolutizeURL(raw string) string {
	relPath := stripToRelPath(raw)
	if relPath == "" {
		return ""
	}
	base := f.uploadURL()
	if base == "" {
		// 未配置 upload_url：返回根相对路径，浏览器按当前域名解析（本地开发默认可用）。
		return "/uploads/" + relPath
	}
	return base + "/uploads/" + relPath
}

// s3AccessURL 生成 S3 访问 URL（对齐 buildAccessUrl：CDN 优先 → path-style → 虚拟主机式）。
//
// 说明：cdn_base_url 走 DB 优先（纯 URL 前缀，改后立即生效）；
// endpoint/bucket/use_ssl/force_path_style 保持 env —— minio client 在启动期固定，
// 若此处改用 DB 值，URL 指向的桶/端点会与实际读写目标错位（改桶后老文件删除失败）。
// s3AccessURL 返回 S3 对象的**纯相对路径**（写入 url 列）。
//
// 极简模型（用户 2026-11-28）：库里只存相对路径，出参由 absolutizeURL 统一拼
// upload_url + "/uploads/" + 相对路径。S3 的 key 本身带 uploads/ 前缀，
// 这里去掉它只留纯相对部分，与 local 模式保持一致。
func (f *Infra) s3AccessURL(key string) string {
	return strings.TrimPrefix(key, "uploads/")
}

// GeneratePresign 生成 S3 PUT 预签名 URL（对齐 /upload/presign）。
// driver!=s3 或 S3 未配置时返回 503（前端应回退到经后端中转的 /upload/file）。
func (f *Infra) GeneratePresign(filename, contentType string, size int64) (*S3Presign, error) {
	if f.client == nil {
		return nil, svcUnavailable()
	}
	if !filecheck.IsAllowedPresignMime(contentType) {
		return nil, errcode.ErrBadRequest.WithKeyf(i18n.UploadTypeNotAllowed, contentType)
	}
	if err := f.checkSizePresign(size, contentType); err != nil {
		return nil, err
	}
	now := time.Now()
	key := fmt.Sprintf("uploads/%s/%s%s",
		now.Format("2006/01/02"), newUUID(), filecheck.ExtOf(filename))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	url, err := f.client.PresignedPutObject(ctx, f.cfg.S3.Bucket, key, PresignExpires*time.Second)
	if err != nil {
		return nil, errcode.ErrInternal.WithKeyf(i18n.UploadPresignFailed, err)
	}
	return &S3Presign{
		UploadURL: url.String(),
		AccessURL: f.s3AccessURL(key),
		Key:       key,
		ExpiresIn: PresignExpires,
	}, nil
}

// ConfirmS3Upload S3 直传确认：校验真实类型（Range 下载头部）→ 去重 → 建记录。
func (f *Infra) ConfirmS3Upload(req S3Confirm, userID string) (*model.Upload, error) {
	if f.client == nil {
		return nil, svcUnavailable()
	}
	if err := f.checkSize(req.Size, req.MimeType); err != nil {
		return nil, err
	}
	if !filecheck.IsAllowedMime(req.MimeType) {
		return nil, errcode.ErrBadRequest.WithKeyf(i18n.UploadTypeNotAllowed, req.MimeType)
	}
	// 去重：hash 或 key。scene 同样必须参与判定（与 uploadOne 同口径）——
	// S3 直传确认也不能让头像复用带水印的图。
	ident := req.Hash
	if ident == "" {
		ident = req.Key
	}
	scene := orDefaultStr(req.Scene, SceneImage)
	// S3 直传不经过服务端处理，永远无水印 → 签名固定为「不加印」，不与有水印的记录混用
	existing, err := f.findByHash(ident, scene, "Efalse")
	if err != nil {
		return nil, err
	}
	if existing != nil {
		_ = f.db.Model(&model.Upload{}).Where("id = ?", existing.ID).
			UpdateColumn("reference_count", gorm.Expr("reference_count + 1")).Error
		return existing, nil
	}
	up := &model.Upload{
		Hash:                   ident,
		OriginalName:           req.OriginalName,
		Storage:                model.UploadStorageS3,
		Filename:               filepath.Base(req.Key),
		Path:                   req.Key,
		URL:                    req.URL,
		Size:                   req.Size,
		MimeType:               filecheck.NormalizeMime(req.MimeType),
		ReferenceCount:         1,
		Scene:                  scene,
		UserID:                 nullableID(userID),
		AuditStatus:            model.UploadAuditPending,
		VideoCompressionStatus: model.VideoCompressionPending,
	}
	if err := f.db.Create(up).Error; err != nil {
		return nil, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "save upload record")
	}
	// S3 直传文件异步后处理：
	//   1) 魔数校验（Range 下载头部嗅探），不合格标记 rejected；
	//   2) 图片走「下载 → 压缩/缩略图 → 回传」链路（s3_image.go），视频入压缩队列。
	go f.verifyS3Magic(up)
	f.dispatchAsync(up)
	return up, nil
}

// verifyS3Magic S3 直传文件异步魔数校验（Range bytes=0-63 下载头部）。
func (f *Infra) verifyS3Magic(up *model.Upload) {
	if f.client == nil || up.Storage != model.UploadStorageS3 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	obj, err := f.client.GetObject(ctx, f.cfg.S3.Bucket, up.Path, minio.GetObjectOptions{})
	if err != nil {
		return
	}
	defer obj.Close()
	head := make([]byte, sniffSize)
	n, _ := io.ReadFull(obj, head)
	detectedExt, _ := filecheck.Detect(head[:n])
	if detectedExt == "" {
		_ = f.db.Model(&model.Upload{}).Where("id = ?", up.ID).
			Update("audit_status", model.UploadAuditApproved).Error
		return
	}
	allowed := filecheck.AllowedExtensions(up.MimeType)
	ok := false
	for _, e := range allowed {
		if strings.EqualFold(e, detectedExt) {
			ok = true
			break
		}
	}
	status := model.UploadAuditApproved
	if !ok {
		status = model.UploadAuditRejected
	}
	_ = f.db.Model(&model.Upload{}).Where("id = ?", up.ID).
		Update("audit_status", status).Error
}

// ---------- 查询 / 删除 ----------

// GetFileInfo 按 ID 查文件（对齐 getFileInfo，NoAuth）。
func (f *Infra) GetFileInfo(id string) (*model.Upload, error) {
	if f.db == nil {
		return nil, svcUnavailable()
	}
	var up model.Upload
	if err := f.db.First(&up, "id = ?", id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errcode.ErrNotFound
		}
		return nil, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "file query")
	}
	// 出参补全：库里只存纯相对路径，完整 URL 在这里拼（用户 2026-11-28 指定）。
	// baseURL 传空 —— 域名一律由配置决定，不依赖请求 Host。
	f.absolutizeUpload(&up)
	return &up, nil
}

// uploadOwnedBy 判断 actorUserID 是否为该记录的上传者。
//
// 空串 = 不校验（系统调用方）。记录没有上传者（游客上传，user_id 为 NULL）时，
// 任何具体用户都不算它的所有者 —— 游客上传的文件只能由管理员删。
func uploadOwnedBy(up *model.Upload, actorUserID string) bool {
	if actorUserID == "" {
		return true
	}
	return up.UserID != nil && *up.UserID == actorUserID
}

// CanViewUpload 判断能否查看这条上传记录的详情：本人或管理员。
//
// actorUserID 为空 = 管理员（已通过 upload:list 权限点）。
func CanViewUpload(up *model.Upload, actorUserID string) bool {
	if actorUserID == "" {
		return true
	}
	return uploadOwnedBy(up, actorUserID)
}

// ListUpload 分页文件列表（对齐 findAll，管理端 upload:list）。
//
// onlyUserID 非空时只返回该用户上传的文件——用于「无 upload:list 权限的登录用户
// 查看自己的上传」（普通用户视角），避免把全站文件暴露给普通账号。
func (f *Infra) ListUpload(page, limit int, sortBy, sortOrder, onlyUserID string) ([]model.Upload, int64, error) {
	return f.ListUploadFiltered(ListUploadFilter{
		Page: page, Limit: limit, SortBy: sortBy, SortOrder: sortOrder, OnlyUserID: onlyUserID,
	})
}

// ListUploadFilter 上传列表筛选条件。
type ListUploadFilter struct {
	Page, Limit       int
	SortBy, SortOrder string
	// OnlyUserID 非空时只返回该用户上传的（普通用户视角）。
	OnlyUserID string
	// Scene 按场景筛选（image / avatar / other）；空 = 不限。
	Scene string
	// Watermarked 按是否带水印筛选；nil = 不限。
	Watermarked *bool
	// Processed 按是否已完成处理筛选；nil = 不限。
	Processed *bool
	// Keyword 按原始文件名模糊匹配；空 = 不限。
	Keyword string
}

// ListUploadFiltered 带筛选的上传列表（T-54）。
//
// OnlyUserID 是**安全边界**而不只是筛选条件：普通用户视角下它由 handler 根据
// 登录态强制赋值，前端传什么都覆盖不了。改这个函数时别把它做成「可选过滤」。
func (f *Infra) ListUploadFiltered(fl ListUploadFilter) ([]model.Upload, int64, error) {
	if f.db == nil {
		return nil, 0, svcUnavailable()
	}
	if fl.Page < 1 {
		fl.Page = 1
	}
	if fl.Limit < 1 || fl.Limit > 100 {
		fl.Limit = 20
	}
	// 排序字段白名单：不直接把客户端传的字符串拼进 ORDER BY（SQL 注入面）。
	// 只支持这两个方向都有索引意义的列；其余一律回落 created_at DESC。
	var order string
	switch fl.SortBy {
	case "size":
		order = "size"
	case "original_name":
		order = "original_name"
	default:
		order = "created_at"
	}
	if strings.EqualFold(fl.SortOrder, "ASC") {
		order += " ASC"
	} else {
		order += " DESC"
	}
	// 同值时的稳定排序：否则分页时相邻两页可能出现/丢失同一条记录
	order += ", id ASC"

	apply := func(q *gorm.DB) *gorm.DB {
		if fl.OnlyUserID != "" {
			q = q.Where("user_id = ?", fl.OnlyUserID)
		}
		if fl.Scene != "" {
			q = q.Where("scene = ?", fl.Scene)
		}
		if fl.Watermarked != nil {
			q = q.Where("watermarked = ?", *fl.Watermarked)
		}
		if fl.Processed != nil {
			q = q.Where("processed = ?", *fl.Processed)
		}
		if kw := strings.TrimSpace(fl.Keyword); kw != "" {
			// 转义 LIKE 通配符，否则用户搜「100%」会匹配到所有文件
			kw = strings.ReplaceAll(kw, `\`, `\\`)
			kw = strings.ReplaceAll(kw, "%", `\%`)
			kw = strings.ReplaceAll(kw, "_", `\_`)
			q = q.Where("original_name ILIKE ?", "%"+kw+"%")
		}
		return q
	}

	var (
		total int64
		list  []model.Upload
	)
	if err := apply(f.db.Model(&model.Upload{})).Count(&total).Error; err != nil {
		return nil, 0, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "file count")
	}
	if err := apply(f.db.Model(&model.Upload{})).Order(order).
		Offset((fl.Page - 1) * fl.Limit).Limit(fl.Limit).Find(&list).Error; err != nil {
		return nil, 0, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "file list query")
	}
	return list, total, nil
}

// RemoveUpload 引用计数 -1；归零时删盘并删记录（对齐 decreaseReferenceCount / remove）。
//
// ⚠️ 本函数**不做归属校验**，调用方必须先过 CanManageUpload。
// 保留无参版本只为兼容迁移脚本等「已确认是系统操作」的调用点。
func (f *Infra) RemoveUpload(id string) error {
	return f.RemoveUploadBy(id, "")
}

// RemoveUploadBy 带归属校验的删除（T-54，2026-12-12 用户指定）。
//
// actorUserID 为空串表示「系统/管理员调用」，跳过归属校验。
//
// 归属校验**放在事务内并锁行**：校验与删除必须在同一事务里完成，
// 否则「先在 handler 查一次归属、再调删除」之间记录可能被换成别人的
// （例如管理员合并账号后改了 user_id），检查就失效了。
// SELECT … FOR UPDATE 同时也防止两次并发删除把引用计数多减。
func (f *Infra) RemoveUploadBy(id, actorUserID string) error {
	if f.db == nil {
		return svcUnavailable()
	}
	return f.db.Transaction(func(tx *gorm.DB) error {
		var up model.Upload
		if err := tx.Set("gorm:query_option", "FOR UPDATE").First(&up, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errcode.ErrNotFound
			}
			return errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "file query")
		}
		if !uploadOwnedBy(&up, actorUserID) {
			return errcode.ErrForbidden
		}
		remaining := up.ReferenceCount - 1
		if remaining <= 0 {
			if err := tx.Delete(&up).Error; err != nil {
				return errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "delete upload record")
			}
			// 事务提交后再删盘（失败仅孤儿文件，不影响一致性）
			go func() { _ = f.removeStored(up.Storage, up.Path) }()
			return nil
		}
		return tx.Model(&model.Upload{}).Where("id = ?", up.ID).
			UpdateColumn("reference_count", remaining).Error
	})
}

// removeStored 删除已存储文件（本地磁盘 / S3），错误仅日志。
func (f *Infra) removeStored(storage, path string) error {
	if path == "" {
		return nil
	}
	if storage == model.UploadStorageS3 {
		if f.client == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = f.client.RemoveObject(ctx, f.cfg.S3.Bucket, path, minio.RemoveObjectOptions{})
		return nil
	}
	// 本地存储：删主文件 + 原图备份 + 全部缩略图变体。
	//
	// # T-54 修掉的两个既有缺陷
	//
	// ① **目录穿越防护写反了，导致本地文件从来不会被删**：
	//   改前是 `strings.HasPrefix(path, f.localDirRoot())`。但 up.Path 存的是**相对键**
	//   （"uploads/2026/…"），而 localDirRoot() 是 "./uploads" —— "uploads/…" 不以
	//   "./uploads" 开头，判断恒为 false，os.Remove 永远不执行。迁移时就是这个写法，
	//   以前只有管理员会删所以没人发现。
	//   现在：先规范化成「存储根下的绝对路径」，再用 filepath.Rel 判断是否仍在根目录内。
	//
	// ② **只删主文件**：一张图在盘上最多 6 个文件（主文件 / .original 原图备份 /
	//   4 个缩略图变体），只删主文件会留 5 个孤儿。规格名可配置（upload_thumbnail_specs），
	//   所以不写死规格列表，而是按「同 stem」枚举同目录下的派生文件。
	f.removeLocalUploadFiles(path)
	return nil
}

// removeLocalUploadFiles 删除一个本地存储上传的全部派生物理文件。
//
// 规则（与写入侧逐条对应）：
//   - 主文件：<stem><ext>          （uploadOne）
//   - 原图备份：<stem>.original<ext> （watermark.go applyWatermarkToFile）
//   - 缩略图：<stem>-<规格>.jpg     （image.go makeThumbnails）
//   - 带水印覆盖的文件：<stem>-wm<hex><ext> 及其派生 —— stem 本身就含 "-wm…"，
//     所以下面按「去掉 -<规格>.jpg / .original<ext> 后的完整前缀」匹配时天然覆盖。
//
// 匹配用「<stem>.」「<stem>-」两种分隔符，避免 stem=abc 误删 abcd.png：
//   - 主文件与原图备份用 '.'  分隔 → 前缀 "<stem>."
//   - 缩略图用 '-' 分隔，但 "-wm…" 后缀也是 '-' → 只对「-」后紧跟已知规格名或 wm 的才删
func (f *Infra) removeLocalUploadFiles(relPath string) {
	// resolveLocalUploadPath 内部已做「规范化后必须位于存储根目录内」的检查（防目录穿越，
	// 只比较词法路径，不追符号链接）；不在根内返回 ok=false，这里直接放弃，不删任何东西。
	abs, ok := resolveLocalUploadPath(relPath, f.absLocalRoot(), f.cwdIfRel())
	if !ok {
		return
	}
	dir := filepath.Dir(abs)
	base := filepath.Base(abs)
	ext := filepath.Ext(base)             // 含点，如 ".png"；无扩展名时为 ""
	stem := strings.TrimSuffix(base, ext) // 不含扩展名；带水印覆盖时形如 <hash>-wm1a2b3c4d

	// 逐个**精确命名**识别派生物，不用前缀模糊匹配。
	//
	// 为什么不能用「<stem>- 开头就删」：stem=deadbeef 时 deadbeef-wm043f4f43.png 也命中，
	// 而那是**同一张原图按另一组水印参数上传的独立产物**（T-53），属于另一条上传记录 ——
	// 等于删 A 的图片时把 B 的也删了（单测抓到的误删）。
	entries, err := os.ReadDir(dir)
	if err != nil {
		return // 主文件所在目录都不在：没东西可删
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if isUploadDerivative(e.Name(), stem, ext) {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// isUploadDerivative 判断 name 是否为「主文件 <stem><ext>」的派生物。
//
// 精确规则，三选一（与写入侧逐条对应）：
//
//	name == stem+ext                  → 主文件
//	name == stem+".original"+ext      → 原图备份（watermark.go applyWatermarkToFile）
//	strings.HasPrefix(name, stem+"-")  → 缩略图，且须同时满足：
//	    • 余下部分不以 "wm" 开头（那是另一条带水印覆盖的上传记录，见 T-53）
//	    • 扩展名为 .jpg（缩略图统一输出 jpg；覆盖产物的主文件保留原扩展名）
//
// 缩略图**不按规格名列表**识别：规格可在后台改（upload_thumbnail_specs），
// 按当前配置枚举会漏删旧规格的缩略图，留下孤儿文件。
func isUploadDerivative(name, stem, ext string) bool {
	if name == stem+ext || name == stem+".original"+ext {
		return true
	}
	rest, ok := strings.CutPrefix(name, stem+"-")
	if !ok || strings.HasPrefix(rest, "wm") {
		return false
	}
	return strings.EqualFold(filepath.Ext(name), ".jpg")
}

// resolveLocalUploadPath 把 up.Path 解析成「存储根目录内的绝对路径」。
//
// # 规则刻意简单：不猜
//
// 只做两件事：
//
//	绝对路径 → 原样（Clean 后）判是否在根目录内
//	相对路径 → 视为「相对进程工作目录的落盘路径」，拼到 cwd 后判是否在根目录内
//
// 本地模式的 up.Path 就是写入侧的落盘路径 filepath.Join(localDir, filename)
// （即 "./uploads/2026/…"），按 cwd 解析后自然落在根目录内，不多拼、不剥前缀。
//
// **不做**「不在根内就剥掉根目录名再重拼」这类兜底：那会让任何逃逸路径
// （uploads/../x、根目录外的绝对路径）都被拉回根目录内，防穿越检查形同虚设
// （单测抓到的真实绕过）。遇到不在根目录内的路径，正确做法是**拒绝并留下孤儿文件**，
// 而不是猜它原本想指哪里 —— 删错文件的代价远高于漏删。
//
// 根目录事后被管理员改过、或库里存了 S3 风格的 "uploads/…" 键时，旧文件会删不到。
// 这是已知且可接受的：那类迁移应当由专门的清理脚本处理，不该在删除请求里猜。
func resolveLocalUploadPath(path, root, cwd string) (string, bool) {
	root = filepath.Clean(root)
	p := filepath.FromSlash(strings.TrimSpace(path))
	if p == "" {
		return "", false
	}
	abs := p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(cwd, abs)
	}
	// 先 Clean 再判界：".." 段在 Clean 之后才会消失，先判后 Clean 会把
	// uploads/../x 误判成根内路径。
	abs = filepath.Clean(abs)
	if abs == root {
		return "", false // 根目录本身不是文件
	}
	return abs, withinRoot(abs, root)
}

// withinRoot 词法判断 abs 是否位于 root 目录内（含相等）。
func withinRoot(abs, root string) bool {
	return abs == root || strings.HasPrefix(abs+string(filepath.Separator), root+string(filepath.Separator))
}

// cwdIfRel 进程工作目录（用于把相对路径转绝对）。
func (f *Infra) cwdIfRel() string {
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// absLocalRoot 本地存储根目录的绝对路径（按进程工作目录解析）。
func (f *Infra) absLocalRoot() string {
	root := f.localDirRoot()
	if abs, err := filepath.Abs(root); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(root)
}

// GetUploadConfig 返回上传配置（对齐 /upload/config，NoAuth，供前端预压缩）。
//
// 所有运行期可调项均为「env 兜底 + DB 优先」（key 见 internal/model/config.go），
// 与真实校验/处理路径共用同一批辅助函数，保证「前端拿到的限制」= 「后端实际执行」。
//
// 返回具名结构 dto.UploadConfigDto 而非 gin.H：对外契约必须由 dto 声明
// （docs/18-DTO复用规范.md），否则 swagger 里 data 是空 {}。
// 同时这也是 /upload/config 的 data.storage.s3 从 null 变「不传」的修法：
// s3 字段是 *dto.UploadS3ConfigDto + omitempty，driver 非 s3 时为 nil → 整个字段不传；
// 而驱动 tri-state 的 gin.H 用 interface{} 装 nil 只会序列化成 null（docs/21）。
func (f *Infra) GetUploadConfig(c *gin.Context) *dto.UploadConfigDto {
	// mb 每个类型只算一次：mb 与 bytes 必须同源，避免两处独立读取在并发改配置时不一致。
	imageMB := f.uploadLimitMB(model.ConfigKeyUploadMaxImageSize, f.cfg.Upload.MaxImageMB, DefaultMaxImageMB)
	videoMB := f.uploadLimitMB(model.ConfigKeyUploadMaxVideoSize, f.cfg.Upload.MaxVideoMB, DefaultMaxVideoMB)
	audioMB := f.uploadLimitMB(model.ConfigKeyUploadMaxAudioSize, f.cfg.Upload.MaxAudioMB, DefaultMaxAudioMB)
	otherMB := f.uploadLimitMB(model.ConfigKeyUploadMaxOtherSize, f.cfg.Upload.MaxOtherMB, DefaultMaxOtherMB)
	const mbBytes = int64(1024 * 1024)
	limits := dto.UploadSizeLimitsDto{
		Image: dto.UploadSizeLimitDto{MB: imageMB, Bytes: int64(imageMB) * mbBytes},
		Video: dto.UploadSizeLimitDto{MB: videoMB, Bytes: int64(videoMB) * mbBytes},
		Audio: dto.UploadSizeLimitDto{MB: audioMB, Bytes: int64(audioMB) * mbBytes},
		Other: dto.UploadSizeLimitDto{MB: otherMB, Bytes: int64(otherMB) * mbBytes},
	}
	var s3Info *dto.UploadS3ConfigDto
	// storage.driver 保持 env：minio client 启动期初始化，改了必须重启，不属于运行期可调项。
	if f.cfg.Storage.Driver == "s3" {
		// S3 五项（endpoint/bucket/region/use_ssl/force_path_style）**故意不读 DB**：
		// minio client 在启动期创建（见本文件 New，storage.go:97-100），对象读写全部走该
		// client，改了 env 必须重启才生效。若展示 DB 值而实际用 env 值，会出现「前端看到
		// 桶 B、实际写桶 A」，删老文件还会删错桶 —— 这类假配置比不迁移更危险，故连种子
		// 一起不落库（lead 2026-11-22 裁定：移出运行期可调清单）。
		// 只有 cdn_base_url 是真运行期生效的（只影响 URL 拼接，不碰 client），保留 DB 优先。
		scheme := "https"
		if !f.cfg.S3.UseSSL {
			scheme = "http"
		}
		s3Info = &dto.UploadS3ConfigDto{
			Region:         f.cfg.S3.Region,
			Bucket:         f.cfg.S3.Bucket,
			Endpoint:       f.cfg.S3.Endpoint,
			CDNDomain:      f.cdnBaseURL(), // DB 优先（cdn_base_url）
			ForcePathStyle: f.cfg.S3.ForcePathStyle,
			Scheme:         scheme,
		}
	}
	// 水印段与 watermark.go 的 watermarkOptions 同源（同 key 常量、同默认值），
	// 保证前端展示的开关/模板/位置/透明度与实际叠加行为一致。
	wmEnabled := f.cfg.Upload.WatermarkEnabled
	wmTemplate := wmDefaultTemplate
	wmPosition := "bottom-right"
	wmType := WmTypeTile // 默认全屏平铺（用户 2026-12-10 指定）
	wmLocation := 9      // 默认右下
	wmOpacity := wmDefaultOpacity
	if f.cfgSvc != nil {
		wmEnabled = f.cfgSvc.GetBool(model.ConfigKeyUploadWatermarkEnabled, wmEnabled)
		wmTemplate = f.cfgSvc.GetString(model.ConfigKeyUploadWatermarkTextTemplate, wmTemplate)
		wmPosition = f.cfgSvc.GetString(model.ConfigKeyUploadWatermarkPosition, wmPosition)
		if v := f.cfgSvc.GetInt(model.ConfigKeyUploadWatermarkOpacityPercent, int(wmDefaultOpacity*100)); v > 0 {
			wmOpacity = float64(v) / 100
		}
		// 形态与九宫格（2026-12-02），与 watermarkOptions 严格同源
		if v := f.cfgSvc.GetInt(model.ConfigKeyUploadWatermarkType, 0); v == WmTypeTile || v == WmTypePosition {
			wmType = v
		}
		if v := f.cfgSvc.GetInt(model.ConfigKeyUploadWatermarkLocation, 0); v >= 1 && v <= 9 {
			wmLocation = v
		} else {
			wmLocation = legacyPositionToLocation(wmPosition)
		}
	}
	return &dto.UploadConfigDto{
		Storage: dto.UploadStorageDto{Type: f.cfg.Storage.Driver, S3: s3Info},
		Compression: dto.UploadCompressionDto{
			Image: dto.UploadCompressionImageDto{
				MaxWidth:                 1920,
				Quality:                  75,
				Format:                   "webp",
				PreserveAnimation:        true,
				SkipPrecompressMimeTypes: []string{"image/gif"},
			},
			Video: dto.UploadCompressionVideoDto{
				Enabled:   true,
				MaxWidth:  1920,
				MaxHeight: 1080,
				CRF:       23,
			},
		},
		Limits: dto.UploadLimitsDto{
			MaxSize:      limits,
			MaxFileCount: f.uploadMaxFileCount(),
		},
		AllowedMimeTypes: filecheck.AllMimeGroups(),
		ImageProcessing: dto.UploadImageProcessingDto{
			CompressionEnabled: f.compressionEnabled(),
			Format:             "webp",
			Quality:            85,
			MaxWidth:           3840,
			MaxHeight:          2160,
			KeepOriginal:       true,
			Animated:           dto.UploadAnimatedOptsDto{StaticThumb: true, OriginalKeepsAnimation: true},
		},
		Watermark: dto.UploadWatermarkDto{
			Enabled:      wmEnabled,
			TextTemplate: wmTemplate,
			Opacity:      wmOpacity,
			Type:         wmType,
			Location:     wmLocation,
			Position:     wmPosition, // 已废弃，仅兼容旧前端
			SkipScenes:   []string{SceneAvatar},
		},
		VideoProcessing: dto.UploadVideoProcessingDto{
			CompressionEnabled: true,
			Preset:             "medium",
			CRF:                23,
			MaxWidth:           1920,
			MaxHeight:          1080,
			VideoBitrate:       "5000k",
			AudioBitrate:       "128k",
			MinCompressSize:    10,
		},
		Queue: dto.UploadQueueDto{
			VideoCompression: queue.QueueVideoCompression,
			TaskType:         queue.TypeVideoCompression,
		},
	}
}

// findByHash 按哈希查已有上传记录；未命中返回 (nil, nil)。
// findByHash 按 (hash, scene) 查已有记录（去重用）。
//
// scene 必须参与判定：水印图（image）与无水印图（avatar）是**不同产物**，
// 只按 hash 查会让两个上传接口互相复用，头像拿到带水印的图（2026-11-28 报障）。
//
// wmSig 同理（T-53）：同一张图按不同水印参数上传也是不同产物。
// 签名 D（沿用后台默认）归一成空串，与加此列之前的老记录保持兼容。
func (f *Infra) findByHash(hash, scene, wmSig string) (*model.Upload, error) {
	if f.db == nil {
		return nil, svcUnavailable()
	}
	if wmSig == "D" {
		wmSig = ""
	}
	var up model.Upload
	// 用裸列比较（不带 COALESCE）—— 与唯一索引 (hash, scene, watermark_sig) 的列一致，才能走索引。
	err := f.db.Where("hash = ? AND scene = ? AND watermark_sig = ?", hash, scene, wmSig).First(&up).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, errcode.ErrInternal.WithKeyf(i18n.CommonOperationFailed, "dedup query")
	}
	return &up, nil
}

// nullableID 空串返回 nil（DB 存 NULL，便于按「游客上传」筛）。
func nullableID(id string) *string {
	if strings.TrimSpace(id) == "" {
		return nil
	}
	v := id
	return &v
}

// orDefault 空值/非正数回退默认值。
func orDefault(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

// ---------- 运行期可调项（env 兜底 + DB 优先） ----------
//
// 统一范式对齐 watermark.go:183-196：先取 env/InfraConfig 值作默认，
// cfgSvc 非 nil 时用 DB config 表覆盖（后台改配置无需重启）。
// 所有读取路径（校验、落盘、URL 生成、删除、/upload/config）都必须走这里的
// 同一批辅助函数，否则 DB 改目录后「写入目录」与「删除前缀判断」会错位。

// uploadLimitMB 单类型上传上限（MB）：env 兜底 → DB 优先。
func (f *Infra) uploadLimitMB(key string, envMB, defMB int) int {
	mb := orDefault(envMB, defMB)
	if f.cfgSvc != nil {
		mb = f.cfgSvc.GetInt(key, mb)
	}
	if mb <= 0 {
		mb = defMB
	}
	return mb
}

// uploadMaxFileCount 单次上传文件数上限：env 兜底 → DB 优先。
func (f *Infra) uploadMaxFileCount() int {
	n := orDefault(f.cfg.Upload.MaxCount, DefaultMaxCount)
	if f.cfgSvc != nil {
		n = f.cfgSvc.GetInt(model.ConfigKeyUploadMaxFileCount, n)
	}
	if n <= 0 {
		n = DefaultMaxCount
	}
	return n
}

// compressionEnabled 图片压缩总开关：env 兜底 → DB 优先。
func (f *Infra) compressionEnabled() bool {
	enabled := f.cfg.Upload.CompressionEnabled
	if f.cfgSvc != nil {
		enabled = f.cfgSvc.GetBool(model.ConfigKeyUploadCompression, enabled)
	}
	return enabled
}

// localDirRoot 本地存储根目录：env 兜底 → DB 优先 → 空值兜底 ./uploads。
//
// 写入（uploadOne）、URL 生成（localURL）、删除（removeStored 的目录穿越前缀判断）、
// 静态路由（LocalDir）必须全部走本函数，保证同源。
func (f *Infra) localDirRoot() string {
	dir := ""
	if f.cfg != nil {
		dir = f.cfg.Storage.LocalDir
	}
	if f.cfgSvc != nil {
		dir = f.cfgSvc.GetString(model.ConfigKeyStorageLocalDir, dir)
	}
	if strings.TrimSpace(dir) == "" {
		return "./uploads"
	}
	return dir
}

// cdnBaseURL CDN 前缀（仅 GetUploadConfig 展示用，不参与 URL 拼接）。
func (f *Infra) cdnBaseURL() string {
	u := f.cfg.CDN.BaseURL
	if f.cfgSvc != nil {
		u = f.cfgSvc.GetString(model.ConfigKeyCDNBaseURL, u)
	}
	return strings.TrimSpace(u)
}

// thumbnailSpecs 缩略图规格：env 兜底 → DB 优先（JSON 数组）→ 单档兜底。
//
// DB 值解析失败、为空、或全部 Size<=0 时回退 env 值，不因配置脏数据中断缩略图生成。
// 本地（ensureThumbnails）与 S3（s3_image.go）两条链路共用本函数，保证同源。
func (f *Infra) thumbnailSpecs() []config.ThumbSpec {
	// nil 防护：cfg 在降级装配/单测里可能为 nil，直接解引用会 panic。
	var specs []config.ThumbSpec
	if f.cfg != nil {
		specs = f.cfg.Upload.ThumbnailSpecs
	}
	if f.cfgSvc != nil {
		if raw := f.cfgSvc.GetString(model.ConfigKeyUploadThumbnailSpecs, ""); strings.TrimSpace(raw) != "" {
			var parsed []config.ThumbSpec
			if err := json.Unmarshal([]byte(raw), &parsed); err == nil && len(parsed) > 0 {
				valid := make([]config.ThumbSpec, 0, len(parsed))
				for _, s := range parsed {
					if s.Size > 0 {
						valid = append(valid, s)
					}
				}
				if len(valid) > 0 {
					specs = valid
				}
			}
		}
	}
	if len(specs) == 0 {
		specs = []config.ThumbSpec{{Name: "thumb", Size: 200}}
	}
	return specs
}

// newUUID 生成 RFC4122 v4 字符串（复用骨架依赖 github.com/google/uuid）。
func newUUID() string { return uuid.NewString() }

// ensure http 方法导入守护（gin 上下文在 handler 层）。
