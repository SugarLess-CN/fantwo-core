// 上传管理 handler（10 个操作 + 删除，对齐 swagger tag「上传管理」）。
//
// 端点与权限（原 upload.controller.ts 的 @Permissions）：
//
//	GET    /upload                     upload:list      文件列表（分页）
//	GET    /upload/info/:id            —（NoAuth）      文件信息
//	GET    /upload/config              —（NoAuth）      上传配置（前端预压缩用）
//	POST   /upload/file                upload:create    上传文件（multipart）
//	POST   /upload/avatar              upload:create    上传头像（固定 scene=avatar，无水印）
//	POST   /upload/presign             upload:create    S3 预签名直传 URL
//	POST   /upload/confirm             upload:create    确认 S3 直传完成
//	GET    /upload/migration/stats     upload:manage    压缩处理统计
//	POST   /upload/migration/process   upload:manage    批量处理未压缩图片
//	POST   /upload/migration/metadata  upload:manage    补充缺失元数据
//	DELETE /upload/:id                 upload:manage    删除文件（引用计数 -1）
package handler

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/jwtx"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/response"
	"github.com/SugarLess-CN/fantwo-core/internal/service/infra"
	"github.com/gin-gonic/gin"
)

// UploadHandler 上传管理端点。
type UploadHandler struct {
	svc *infra.Infra
}

// NewUploadHandler 构造上传 handler。
func NewUploadHandler(svc *infra.Infra) *UploadHandler { return &UploadHandler{svc: svc} }

// List GET /upload（对齐 findAll：page/limit/sortBy/sortOrder）。
//
//	@Summary	上传记录列表
//	@Tags		上传
//	@Produce	json
//	@Security	BearerAuth
//	@Param		page query int false "页码" example(1)
//	@Param		limit query int false "每页条数" example(10)
//	@Param		sort_by query string false "排序字段" Enums(created_at, updated_at, size, original_name)
//	@Param		sort_order query string false "排序方向" Enums(asc, desc)
//	@Success	200	{object}	dto.ResponsePageBody{data=dto.PageBody{list=[]dto.UploadDto}}
//	@ID			UploadController_findAll
//	@Router		/upload [get]
func (h *UploadHandler) List(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	// 归一化后再传给分页包装（limit=0 会导致 TotalPages 除零）
	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	// 权限降级：有 upload:list 看全站（原实现语义）；否则只返回自己的上传，
	// 避免普通登录用户被 403 挡住「我的上传」这类前端场景，同时不泄露他人文件。
	onlyUserID := ""
	if !infraHasPermission(c, "upload:list") {
		onlyUserID = infraCurrentUserID(c)
		if onlyUserID == "" {
			response.Fail(c, errcode.ErrForbidden)
			return
		}
	}
	list, total, err := h.svc.ListUpload(page, limit, c.Query("sort_by"), c.Query("sort_order"), onlyUserID)
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	out := make([]dto.UploadDto, 0, len(list))
	for _, up := range list {
		out = append(out, infraFormatUpload(up))
	}
	response.SuccessPage(c, out, total, page, limit)
}

// Info GET /upload/info/:id（NoAuth；不存在返回 data:null，对齐原实现 findOne 返回 null）。
//
//	@Summary	上传记录详情
//	@Tags		上传
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "上传记录 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.UploadDto}
//	@ID			UploadController_getFileInfo
//	@Router		/upload/info/{id} [get]
func (h *UploadHandler) Info(c *gin.Context) {
	up, err := h.svc.GetFileInfo(c.Param("id"))
	if err != nil {
		if e, ok := err.(*errcode.Err); ok && e.HTTP == http.StatusNotFound {
			response.Success(c, nil) // 原实现 return null 而非 404
			return
		}
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, infraFormatUpload(*up))
}

// Config GET /upload/config（NoAuth）。
//
//	@Summary	上传限制配置（含水印当前生效值）
//	@Description	返回服务端当前生效的上传与水印配置（**只读快照，不是上传入参**）。
//	@Description	⚠️ **水印默认满屏平铺**：不配置任何参数时，所有图片一律打全屏斜向水印。
//	@Description	要「不打水印」需显式设 watermark.enabled=false；
//	@Description	要「只在边角打一个」需显式设 watermark.type=2 且给 location（1~9）。
//	@Description	改配置走 PATCH /config/group/upload（管理端权限），上传接口本身不接受水印参数。
//	@Tags		上传
//	@Produce	json
//	@Success	200	{object}	dto.ResponseBody{data=dto.UploadConfigDto}
//	@ID			UploadController_getUploadConfig
//	@Router		/upload/config [get]
func (h *UploadHandler) Config(c *gin.Context) {
	response.Success(c, h.svc.GetUploadConfig(c))
}

// UploadFile POST /upload/file（multipart，任意字段名，scene 默认 image）。
//
//	@Summary	上传文件（默认自动打满屏水印，可单次覆盖）
//	@Description	⚠️ **默认行为：服务端按后台配置叠加水印**（当前默认为全屏平铺）。
//	@Description	不传 watermark 参数 = 完全沿用后台默认；传了则**只覆盖给出的字段**，其余仍沿用默认。
//	@Description	两条覆盖救不回来的硬约束：① scene=avatar 一律不加水印；
//	@Description	② 后台 upload_watermark_enabled=false 时整站停打，传 enabled=true 也不会强行打开。
//	@Description	当前生效的默认值见 GET /upload/config。
//	@Description	响应 watermarked 字段标明本次是否实际加了水印。
//	@Tags		上传
//	@Accept		multipart/form-data
//	@Produce	json
//	@Security	BearerAuth
//	@Param		file formData file true "文件本体"
//	@Param		scene formData string false "场景：image/avatar/other（avatar 不加水印，覆盖也无效）" example(image)
//	@Description	watermark 字段（JSON 对象字符串，各字段均可省略）：
//	@Description	`enabled`(bool 本次是否加印) / `type`(1 全屏平铺, 2 单点) /
//	@Description	`location`(1~9 九宫格，仅 type=2 生效) / `text`(文字原文，支持 {nickname} {username} {site}) /
//	@Description	`opacity`(0~1) / `font_size`(像素，0=按图宽等比)。
//	@Description	示例：`{"enabled":false}` 不加印；`{"type":2,"location":3,"text":"仅供预览"}` 右上角单点。
//	@Param		watermark formData string false "单次水印覆盖，JSON 对象字符串，见上方说明" example({"type":2,"location":3})
//	@Failure	400	{object}	dto.ResponseBody	"watermark 字段非法（非 JSON 对象 / 未知字段 / 取值越界）"
//	@Success	200	{object}	dto.ResponseBody{data=[]dto.UploadDto}
//	@ID			UploadController_uploadFile
//	@Router		/upload/file [post]
func (h *UploadHandler) UploadFile(c *gin.Context) { h.upload(c, "") }

// UploadAvatar POST /upload/avatar（固定 scene=avatar，不加水印）。
//
//	@Summary	上传头像（固定 scene=avatar，默认豁免水印）
//	@Description	头像在 skip_scenes 默认名单里，**不加水印** —— 这是唯一默认豁免的场景。
//	@Description	其余上传场景一律按服务端配置打满屏水印。
//	@Tags		上传
//	@Accept		multipart/form-data
//	@Produce	json
//	@Security	BearerAuth
//	@Description	头像**不接受水印覆盖**：scene=avatar 是硬约束，传 watermark 也会被忽略。
//	@Param		file formData file true "头像文件本体"
//	@Success	200	{object}	dto.ResponseBody{data=[]dto.UploadDto}
//	@ID			UploadController_uploadAvatar
//	@Router		/upload/avatar [post]
func (h *UploadHandler) UploadAvatar(c *gin.Context) { h.upload(c, infra.SceneAvatar) }

// upload 两个上传端点的共用实现（对齐 UploadController.handleUpload）。
func (h *UploadHandler) upload(c *gin.Context, forcedScene string) {
	form, err := c.MultipartForm()
	if err != nil {
		response.FailKey(c, errcode.ErrBadRequest, i18n.UploadMultipartRequired)
		return
	}
	// AnyFilesInterceptor 语义：任意字段名都收（优先 files，其次第一个非元数据字段）
	files := form.File["files"]
	if len(files) == 0 {
		for field, fhs := range form.File {
			if field == "metadata" || field == "scene" {
				continue
			}
			files = fhs
			break
		}
	}
	if len(files) == 0 {
		response.FailKey(c, errcode.ErrBadRequest, i18n.UploadNoFile)
		return
	}

	metadata, err := infraParseUploadMetadata(infraFirstValue(form.Value["metadata"]))
	if err != nil {
		response.FailKey(c, errcode.ErrBadRequest, i18n.UploadMetadataInvalid)
		return
	}

	scene := forcedScene
	if scene == "" {
		scene = infraFirstValue(form.Value["scene"])
	}
	if scene == "" {
		scene = infra.SceneImage
	}

	// 请求级水印覆盖（T-53）。forcedScene 非空 = /upload/avatar，水印参数没有意义，不解析
	//（传了也不报错：对头像传 watermark 不是「非法请求」，只是无效）。
	var ov *infra.WatermarkOverride
	if forcedScene == "" {
		if raw := strings.TrimSpace(infraFirstValue(form.Value["watermark"])); raw != "" {
			ov, err = infraParseWatermarkOverride(raw)
			if err != nil {
				response.Fail(c, infraErrOrNil(err))
				return
			}
		}
	}

	uploads, err := h.svc.HandleUpload(files, metadata, scene, infraCurrentUserID(c), ov)
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	out := make([]dto.UploadDto, 0, len(uploads))
	for _, up := range uploads {
		out = append(out, infraFormatUpload(up))
	}
	response.Success(c, out)
}

// Presign POST /upload/presign（S3 直传预签名）。
//
//	@Summary	S3 预签名直传（⚠️ 此路径不加水印）
//	@Description	⚠️ **直传路径绕过服务端图像处理，不会叠加水印**。
//	@Description	文件由客户端直接 PUT 到 S3，服务端只发签名与建记录（见 /upload/confirm），
//	@Description	因此 watermark.enabled / type 等配置对这条链路无效。
//	@Description	需要强制水印的场景请改用 POST /upload/file（服务端处理链路）。
//	@Tags		上传
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		body body dto.PresignRequest true "filename/contentType/size 均必填"
//	@Success	200	{object}	dto.ResponseBody{data=dto.PresignResultDto}
//	@ID			UploadController_generatePresignedUrl
//	@Router		/upload/presign [post]
func (h *UploadHandler) Presign(c *gin.Context) {
	// 绑定 dto 的请求结构（而不是 handler 私有匿名结构）：文档声明的字段
	// 与实际解析的字段必须同源，否则改一处漏一处（docs/18-DTO复用规范.md）。
	var req dto.PresignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailKey(c, errcode.ErrBadRequest, i18n.UploadPresignFieldsRequired)
		return
	}
	res, err := h.svc.GeneratePresign(req.Filename, req.ContentType, req.Size)
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, res)
}

// Confirm POST /upload/confirm（确认 S3 直传完成并建记录）。
//
//	@Summary	确认直传完成入库（⚠️ 不补水印）
//	@Description	仅建 uploads 记录，**不做图像处理、不加水印、不出缩略图**。
//	@Description	与 POST /upload/file 的区别：后者走完整服务端链路（压缩+水印+四档缩略图）。
//	@Description	响应 watermarked 恒为 false。
//	@Tags		上传
//	@Accept		json
//	@Produce	json
//	@Security	BearerAuth
//	@Param		body body dto.ConfirmUploadRequest true "key/url/originalName/mimeType/size 必填"
//	@Success	200	{object}	dto.ResponseBody{data=dto.UploadDto}
//	@ID			UploadController_confirmUpload
//	@Router		/upload/confirm [post]
func (h *UploadHandler) Confirm(c *gin.Context) {
	var body dto.ConfirmUploadRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		response.FailKey(c, errcode.ErrBadRequest, i18n.UploadPresignFieldsRequired)
		return
	}
	if body.Scene != "" && body.Scene != infra.SceneAvatar && body.Scene != infra.SceneImage && body.Scene != infra.SceneOther {
		response.FailKey(c, errcode.ErrBadRequest, i18n.UploadSceneInvalid)
		return
	}
	// dto 请求结构 → service 入参（service 签名保持不动，转换只发生在 handler 边界）
	req := infra.S3Confirm{
		Key: body.Key, URL: body.URL, OriginalName: body.OriginalName,
		MimeType: body.MimeType, Size: body.Size, Hash: body.Hash, Scene: body.Scene,
	}
	up, err := h.svc.ConfirmS3Upload(req, infraCurrentUserID(c))
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, infraFormatUpload(*up))
}

// MigrationStats GET /upload/migration/stats（upload:manage）。
//
//	@Summary	迁移统计
//	@Tags		上传
//	@Produce	json
//	@Security	BearerAuth
//	@Success	200	{object}	dto.ResponseBody{data=dto.MigrationStatsDto}
//	@ID			UploadController_getMigrationStats
//	@Router		/upload/migration/stats [get]
func (h *UploadHandler) MigrationStats(c *gin.Context) {
	stats, err := h.svc.MigrationStats(c.Request.Context())
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, stats)
}

// MigrationProcess POST /upload/migration/process（upload:manage）。
// 参数可来自 query（limit、dryRun）或 body（对齐原实现两处都读）。
//
//	@Summary	执行本地→S3 迁移
//	@Tags		上传
//	@Produce	json
//	@Security	BearerAuth
//	@Param		body body dto.MigrationProcessRequest false "limit/dryRun（query 同名参数并存，body 优先）"
//	@Param		limit query int false "每批处理条数，默认 100" example(100)
//	@Param		dry_run query bool false "只统计不写库" example(false)
//	@Success	200	{object}	dto.ResponseBody{data=dto.MigrationProcessResultDto}
//	@ID			UploadController_processUncompressedImages
//	@Router		/upload/migration/process [post]
func (h *UploadHandler) MigrationProcess(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	dryRun := c.Query("dry_run") == "true"
	// body 覆盖 query（原 controller 只读 query，但 swagger 声明了 body，取并集更宽容）
	var body dto.MigrationProcessRequest
	if err := c.ShouldBindJSON(&body); err == nil {
		if body.Limit != nil && *body.Limit > 0 {
			limit = *body.Limit
		}
		if body.DryRun != nil {
			dryRun = *body.DryRun
		}
	}
	res, err := h.svc.MigrationProcess(c.Request.Context(), limit, dryRun)
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, res)
}

// MigrationMetadata POST /upload/migration/metadata（upload:manage）。
//
//	@Summary	回填元数据
//	@Tags		上传
//	@Produce	json
//	@Security	BearerAuth
//	@Param		limit query int false "本批上限（默认 100）" example(10)
//	@Success	200	{object}	dto.ResponseBody{data=dto.MigrationFillResultDto}
//	@ID			UploadController_fillMissingMetadata
//	@Router		/upload/migration/metadata [post]
func (h *UploadHandler) MigrationMetadata(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	res, err := h.svc.MigrationFillMetadata(c.Request.Context(), limit)
	if err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, res)
}

// Remove DELETE /upload/:id（引用计数 -1，归零删盘删记录）。
//
//	@Summary	删除上传记录
//	@Tags		上传
//	@Produce	json
//	@Security	BearerAuth
//	@Param		id path string true "上传记录 ID" example(9f1d2e34-5678-4abc-9def-0123456789ab)
//	@Success	200	{object}	dto.ResponseBody{data=dto.DeletedDto}
//	@ID			UploadController_remove
//	@Router		/upload/{id} [delete]
func (h *UploadHandler) Remove(c *gin.Context) {
	if err := h.svc.RemoveUpload(c.Param("id")); err != nil {
		response.Fail(c, infraErrOrNil(err))
		return
	}
	response.Success(c, dto.DeletedDto{Deleted: true})
}

// ---------- 工具 ----------

// infraFormatUpload 组装上传文件响应体（jsonb 列还原为结构化字段，对齐原实体序列化）。
//
// 返回具名 dto.UploadDto 而非 gin.H：
//   - swagger 的 data 才有字段定义（docs/18-DTO复用规范.md）；
//   - 空值口径由 dto 的 json tag 统一表达（docs/21-JSON序列化规范.md）：
//     字符串空 → ""、thumbnails 空 → []、original/job/auditResult 空 → 整个字段不传。
//     改前 userId 直接塞 *string，游客上传会输出 null；现在是 ""。
func infraFormatUpload(up model.Upload) dto.UploadDto {
	return dto.UploadDto{
		ID:                     up.ID,
		Hash:                   up.Hash,
		OriginalName:           up.OriginalName,
		Storage:                up.Storage,
		Filename:               up.Filename,
		Path:                   up.Path,
		URL:                    up.URL,
		Size:                   up.Size,
		MimeType:               up.MimeType,
		ReferenceCount:         up.ReferenceCount,
		Processed:              up.Processed,
		Watermarked:            up.Watermarked,
		VideoCompressionStatus: up.VideoCompressionStatus,
		AuditStatus:            up.AuditStatus,
		Scene:                  up.Scene,
		UserID:                 infraStrOrEmpty(up.UserID),
		CreatedAt:              infraTimeText(up.CreatedAt),
		UpdatedAt:              infraTimeText(up.UpdatedAt),
		Thumbnails: infraDecodeSlice(up.ThumbsJSON, func(t model.UploadThumbnail) dto.UploadThumbnailDto {
			return dto.UploadThumbnailDto{
				Name: t.Name, URL: t.URL, Path: t.Path,
				Size: t.Size, Width: t.Width, Height: t.Height,
			}
		}),
		Original:            infraUnmarshalPtr[dto.UploadOriginalDto](up.OriginalJSON),
		VideoCompressionJob: infraUnmarshalPtr[dto.UploadVideoJobDto](up.VideoJobJSON),
		AuditResult:         infraUnmarshalPtr[dto.UploadAuditResultDto](up.AuditResultJS),
	}
}

// infraStrOrEmpty 指针字符串 → 值类型；nil 时返回 ""。
//
// 对外 JSON 规范要求字符串空时是 ""，不是 null（docs/21 §一）。model.Upload.UserID
// 保持 *string（数据库要区分「游客上传」的 SQL NULL），转换只发生在这里。
func infraStrOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// infraTimeText 时间 → RFC3339 文本（对外时间字段统一用字符串，与 dto.UserDto 同口径）。
func infraTimeText(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// infraUnmarshalPtr 把 jsonb 文本解析成具名结构指针；空 / 'null' / 非法 JSON 一律 nil。
//
// nil + `json:",omitempty"` 的效果是**整个字段不传** —— 这是 docs/21 对
// 「对象 / 嵌套结构空值」的唯一正确表示。改前用 interface{} 装 nil，序列化结果是 null。
func infraUnmarshalPtr[T any](raw string) *T {
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" {
		return nil
	}
	var v T
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return nil
	}
	return &v
}

// infraDecodeSlice 把 jsonb 数组文本解析成具名 dto 切片；任何异常输入返回空切片 []。
//
// 集合的空值语义是「空数组」而非「null」（docs/21 §一）：json.Marshal 对 nil 切片
// 输出 null、对空切片输出 []，这是语言特性不是配置能改的，只能在这里保证非 nil。
// 输入为空串 / 'null'（压缩关闭时 model.Upload.BeforeCreate 写入的字面量）/
// 非法 JSON / JSON 非数组时一律返回 make 出来的空切片（T-34b5 的契约延续）。
func infraDecodeSlice[M, D any](raw string, conv func(M) D) []D {
	out := make([]D, 0)
	s := strings.TrimSpace(raw)
	if s == "" || s == "null" {
		return out
	}
	var list []M
	if err := json.Unmarshal([]byte(s), &list); err != nil || list == nil {
		return out
	}
	for _, item := range list {
		out = append(out, conv(item))
	}
	return out
}

// infraParseUploadMetadata 解析 metadata JSON（兼容单个对象与数组）。
func infraParseUploadMetadata(raw string) ([]infra.UploadMetaItem, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var list []infra.UploadMetaItem
	if err := json.Unmarshal([]byte(raw), &list); err == nil {
		return list, nil
	}
	var single infra.UploadMetaItem
	if err := json.Unmarshal([]byte(raw), &single); err != nil {
		return nil, err
	}
	return []infra.UploadMetaItem{single}, nil
}

// infraFirstValue 取 multipart 值列表首项。
func infraFirstValue(v []string) string {
	if len(v) > 0 {
		return v[0]
	}
	return ""
}

// infraRequestBaseURL 推导请求根 URL（本地存储无 CDN 时拼绝对地址，对齐 getRequestBaseUrl）。
func infraRequestBaseURL(c *gin.Context) string {
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	host := c.Request.Host
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

// infraErrOrNil 把 service 层返回的 error 归一成 *errcode.Err（response.Fail 的入参类型）。
//
// service 层统一以 error 接口返回（便于 errors.Is 判断与包装），
// handler 层在这里做一次收敛：已是 *errcode.Err 直接透传，其它按 500 处理。
func infraErrOrNil(err error) *errcode.Err {
	if err == nil {
		return nil
	}
	if e, ok := err.(*errcode.Err); ok {
		return e
	}
	return errcode.ErrInternal.With(err.Error())
}

// infraHasPermission 判断当前 claims 是否含某权限点（OR 语义单点查）。
func infraHasPermission(c *gin.Context, perm string) bool {
	raw, exists := c.Get(middleware.CtxUserKey)
	if !exists {
		return false
	}
	claims, ok := raw.(*jwtx.Claims)
	if !ok || claims == nil {
		return false
	}
	for _, p := range claims.Permissions {
		if p == perm {
			return true
		}
	}
	return false
}

// 让 dto 包成为本文件的真实 import：swag 按「注释所在文件的 import」解析跨包类型，
// 本文件的注解写了 dto.Xxx，这里必须引用一次（不参与运行逻辑）。
var _ = dto.ResponseBody{}

// infraParseWatermarkOverride 解析表单字段 watermark（JSON 对象字符串）为请求级覆盖。
//
// 只接受对象；每个字段只看**是否出现**，出现即生效（含 false / 0 / 空串）——
// 所以全部用指针解码，不能让 json 把「没出现」和「零值」混为一谈。
// 非法 JSON、非对象、取值越界都返回 400，不静默纠正：客户端传错多半是 bug，
// 悄悄当默认值会让前端以为生效了。
func infraParseWatermarkOverride(raw string) (*infra.WatermarkOverride, error) {
	var ov infra.WatermarkOverride
	dec := json.NewDecoder(strings.NewReader(raw))
	// 不允许未知字段：拼写错误（如 "loaction"）应当场暴露，而不是被忽略后「看起来生效了」
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ov); err != nil {
		return nil, errcode.ErrBadRequest.WithKey(infraWatermarkInvalidKey)
	}
	if err := ov.Validate(); err != nil {
		return nil, err
	}
	return &ov, nil
}

// infraWatermarkInvalidKey watermark 表单字段无法解析时的 message key。
const infraWatermarkInvalidKey = i18n.UploadWatermarkInvalid
