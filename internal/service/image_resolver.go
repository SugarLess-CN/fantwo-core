package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"gorm.io/gorm"
)

// ImageResolver 把图片地址批量组装成「原图 + 三档缩略图」对象（dto.ImageDto）。
//
// 2026-12-02 用户指定：缩略图**内嵌进原图片字段**，不再单开 xxx_thumbnails。
//   - 单图字段（cover / avatar / background / image_url / url）→ dto.ImageDto
//   - 多图字段（images）→ []dto.ImageDto，与图片数量逐一对应
//
// 为什么批量：文章列表一页就是 cover + images[] + 作者头像，几十个图；逐条查是 N+1。
//
// 匹配口径（踩过的坑）：
//   - 入参是对外绝对地址，先经 stripToRelPath 归一化成「无 uploads/ 前缀、正斜杠」的相对路径。
//   - 库里 uploads.path 是历史遗留的 Windows 反斜杠 + 带 uploads/ 前缀
//     （`uploads\2026\11\19\ab\cd\hash.png`），形状不同，所以 SQL 侧用同样的归一化表达式比较，
//     并配**表达式索引** idx_uploads_path_norm 保证可命中。
type ImageResolver struct {
	db  *gorm.DB
	cfg ConfigReader
}

// imageChunk 单次 IN 查询的最大元素数（避免超长 SQL / 参数上限）。
const imageChunk = 500

// NewImageResolver 构造解析器。db 为 nil 时退化为「只填 origin」（降级安全）。
func NewImageResolver(db *gorm.DB, cfg ConfigReader) *ImageResolver {
	return &ImageResolver{db: db, cfg: cfg}
}

// imageNormExpr 与 migration 里的表达式索引**必须逐字一致**，否则索引失效。
//
// ⚠️ 表达式里**绝对不能出现 `?`**：GORM 把 `?` 当 SQL 占位符，
// 原来写 `'^/?uploads/'`（正则里的"可选斜杠"）会被替换成
// `'^/('<第一个参数>')uploads/'` —— 语法错误 42601，整批解析静默失败。
// 所以用 ltrim 先去掉前导斜杠，正则里就不需要"可选"了。
const imageNormExpr = `regexp_replace(ltrim(replace(path, '\', '/'), '/'), '^uploads/', '')`

// Batch 批量解析：返回 map[归一化相对路径]dto.ImageDto，每项的 Origin 已填好绝对地址。
//
// 查不到上传记录（外链 / 已删除 / 非本站上传）的图片**也会出现在 map 里**，
// 只是三档尺寸为空 —— 调用方拿到的 origin 始终是原始地址，不会因为没缩略图就丢失图片。
func (r *ImageResolver) Batch(ctx context.Context, urls []string) map[string]dto.ImageDto {
	out := make(map[string]dto.ImageDto, len(urls))
	if len(urls) == 0 {
		return out
	}
	// 先按入参填 origin（即使查不到记录，origin 也不能丢）
	uniq := make([]string, 0, len(urls))
	seen := make(map[string]struct{}, len(urls))
	for _, u := range urls {
		if strings.TrimSpace(u) == "" {
			continue
		}
		rel := stripToRelPath(u)
		if rel == "" {
			continue
		}
		if _, ok := seen[rel]; ok {
			continue
		}
		seen[rel] = struct{}{}
		uniq = append(uniq, rel)
		out[rel] = dto.ImageDto{Origin: normalizeUploadURL(r.cfg, u)}
	}
	if r == nil || r.db == nil || len(uniq) == 0 {
		return out
	}
	for start := 0; start < len(uniq); start += imageChunk {
		end := start + imageChunk
		if end > len(uniq) {
			end = len(uniq)
		}
		r.queryChunk(ctx, uniq[start:end], out)
	}
	// 缩略图变体回退（2026-12-09 用户反馈「评论只有一张原图」）。
	//
	// 正文里常插的是缩略图（xxx-small.jpg），而 uploads.path 存的是原图 xxx.jpg，
	// 精确匹配查不到 → 三档全空。这里对「没查到尺寸」且是变体路径的项，
	// 用候选原图路径再查一次；命中则把四档补上，**origin 仍保留用户插的那张**
	// （尊重作者选择 —— 他插 small 就是想让正文显示小图）。
	r.resolveThumbVariants(ctx, uniq, out)
	return out
}

// resolveThumbVariants 对缩略图变体路径做二次查询，补齐 large/medium/small。
//
// 只处理「首轮没拿到任何尺寸」的项，避免对正常原图做多余查询。
// 整批一次 IN 查询（候选数 = 未命中变体数 × 5 种扩展名），不逐项查。
func (r *ImageResolver) resolveThumbVariants(ctx context.Context, uniq []string, out map[string]dto.ImageDto) {
	if r == nil || r.db == nil {
		return
	}
	// variantRel → 候选原图 rel 列表
	cand := make(map[string][]string)
	allCand := make([]string, 0, len(uniq))
	for _, rel := range uniq {
		cur := out[rel]
		if cur.Small != "" || cur.Medium != "" || cur.Large != "" {
			continue // 首轮已拿到尺寸，无需回退
		}
		paths := originPathOfThumb(rel)
		if len(paths) == 0 {
			continue
		}
		cand[rel] = paths
		allCand = append(allCand, paths...)
	}
	if len(allCand) == 0 {
		return
	}
	// 借 queryChunk 查候选：它把结果写进临时 map（key 是候选原图 rel）
	tmp := make(map[string]dto.ImageDto, len(allCand))
	for _, p := range allCand {
		tmp[p] = dto.ImageDto{}
	}
	for start := 0; start < len(allCand); start += imageChunk {
		end := start + imageChunk
		if end > len(allCand) {
			end = len(allCand)
		}
		r.queryChunk(ctx, allCand[start:end], tmp)
	}
	// 回填：按候选优先级取第一个命中的，只补尺寸不动 origin。
	//
	// ⚠️ 判命中要看**尺寸**而非 Origin：queryChunk 走 fillThumbs，
	// 它只写 Large/Medium/Small，**从不设 Origin**（Origin 由 Batch 首轮填）。
	// 第一版用 got.Origin == "" 判空 → 永远判不命中，回退等于没做（真机实测踩到）。
	for rel, paths := range cand {
		for _, p := range paths {
			got, ok := tmp[p]
			if !ok || (got.Small == "" && got.Medium == "" && got.Large == "") {
				continue
			}
			cur := out[rel]
			cur.Large, cur.Medium, cur.Small = got.Large, got.Medium, got.Small
			out[rel] = cur
			break
		}
	}
}

// queryChunk 单批 IN 查询并把缩略图填进已有条目（保留其 Origin）。
func (r *ImageResolver) queryChunk(ctx context.Context, rels []string, out map[string]dto.ImageDto) {
	type row struct {
		Norm   string
		Thumbs string
	}
	var rows []row
	err := r.db.WithContext(ctx).
		Model(&model.Upload{}).
		Select(imageNormExpr+" AS norm, COALESCE(thumbnails::text, '') AS thumbs").
		Where(imageNormExpr+" IN ?", rels).
		Scan(&rows).Error
	if err != nil {
		// 解析失败不影响主流程：origin 已经在 Batch 里填好，只是没有尺寸
		return
	}
	for _, rw := range rows {
		img, ok := out[rw.Norm]
		if !ok {
			continue
		}
		fillThumbs(&img, rw.Thumbs, r.cfg)
		out[rw.Norm] = img
	}
}

// fillThumbs 把 uploads.thumbnails jsonb 的三档尺寸填进 ImageDto（origin 不动）。
//
// 空串 / 字面量 "null" / 空数组 / 解析失败 一律不改动（尺寸留空），不 panic。
// 未知档位名（配置加过新档）忽略。`thumb`(200) 按用户要求**不暴露**。
func fillThumbs(dst *dto.ImageDto, raw string, cfg ConfigReader) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return
	}
	var items []model.UploadThumbnail
	if json.Unmarshal([]byte(raw), &items) != nil {
		return
	}
	for _, it := range items {
		url := normalizeUploadURL(cfg, it.URL)
		switch it.Name {
		case "large":
			dst.Large = url
		case "medium":
			dst.Medium = url
		case "small":
			dst.Small = url
		}
	}
}

// Image 单张图片 → 对象（无缩略图时只有 origin）。
func (r *ImageResolver) Image(ctx context.Context, url string) dto.ImageDto {
	if strings.TrimSpace(url) == "" {
		return dto.ImageDto{}
	}
	if r == nil {
		return dto.ImageDto{Origin: url}
	}
	return r.Batch(ctx, []string{url})[stripToRelPath(url)]
}

// Images 多张图片 → **与入参等长**的对象切片（前端按下标对齐，不返回 nil）。
//
// 空字符串位置得到零值（origin 也是 ""），保持下标对齐。
func (r *ImageResolver) Images(ctx context.Context, urls []string) []dto.ImageDto {
	out := make([]dto.ImageDto, 0, len(urls))
	if len(urls) == 0 {
		return out
	}
	if r == nil {
		for _, u := range urls {
			if strings.TrimSpace(u) == "" {
				out = append(out, dto.ImageDto{})
				continue
			}
			out = append(out, dto.ImageDto{Origin: u})
		}
		return out
	}
	m := r.Batch(ctx, urls)
	for _, u := range urls {
		if strings.TrimSpace(u) == "" {
			out = append(out, dto.ImageDto{})
			continue
		}
		out = append(out, m[stripToRelPath(u)])
	}
	return out
}

// imageOf 无 DB 时的降级构造：只有 origin（用于不需要缩略图的场景 / 解析器未注入）。
func imageOf(cfg ConfigReader, raw string) dto.ImageDto {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return dto.ImageDto{}
	}
	return dto.ImageDto{Origin: normalizeUploadURL(cfg, raw)}
}

// imagesOf 无 DB 时的批量降级构造。
func imagesOf(cfg ConfigReader, raw []string) []dto.ImageDto {
	out := make([]dto.ImageDto, 0, len(raw))
	for _, u := range raw {
		out = append(out, imageOf(cfg, u))
	}
	return out
}

// defaultImages 进程级默认解析器（2026-12-02）。
//
// 为什么要它：用户域/内容域各自持有 Deps，逐个接线要改很多构造点且容易漏。
// 装配期设置一次，各处没显式注入时自动回退到它 —— 与 uploadURLBase 同一思路。
// 未设置（单测 / 降级启动）时为 nil，各处按「只有 origin」处理，不 panic。
var defaultImages *ImageResolver

// SetDefaultImageResolver 设置进程级默认图片解析器（装配期调用一次）。
func SetDefaultImageResolver(r *ImageResolver) { defaultImages = r }

// imageResolverOr 取有效解析器：显式注入优先，其次进程级默认。
func imageResolverOr(explicit *ImageResolver) *ImageResolver {
	if explicit != nil {
		return explicit
	}
	return defaultImages
}
