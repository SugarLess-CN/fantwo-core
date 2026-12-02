package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"gorm.io/gorm"
)

// ThumbnailResolver 把图片地址批量映射成四档缩略图集合（2026-12-02 用户指定）。
//
// 为什么要"批量 + 独立"：
//   - 文章列表一次要解析 cover + images[] + 作者头像，几十条图片；逐条查是典型 N+1。
//   - 它只依赖 db + cfg，不 import 任何业务 service，便于各域复用。
//
// 匹配口径（踩过的坑）：
//   - 入参是**对外展示的绝对地址**（可能带 upload_url 域名），先经 stripToRelPath
//     归一化成「不带 uploads/ 前缀的正斜杠相对路径」。
//   - 库里的 `uploads.path` 是历史遗留的 **Windows 反斜杠 + 带 uploads/ 前缀**
//     （如 `uploads\2026\11\19\ab\cd\hash.png`），与归一化结果形状不同，
//     所以 SQL 侧用同样的归一化表达式比较，并配**表达式索引**保证可命中。
type ThumbnailResolver struct {
	db  *gorm.DB
	cfg ConfigReader
}

// thumbnailChunk 单次 IN 查询的最大元素数（避免超长 SQL / 参数上限）。
const thumbnailChunk = 500

// NewThumbnailResolver 构造解析器。db 为 nil 时 Batch 直接返回空 map（降级安全）。
func NewThumbnailResolver(db *gorm.DB, cfg ConfigReader) *ThumbnailResolver {
	return &ThumbnailResolver{db: db, cfg: cfg}
}

// defaultThumbs 进程级默认解析器（2026-12-02）。
//
// 为什么要它：用户域/内容域各自持有 Deps，逐个接线要改很多构造点且容易漏。
// 装配期设置一次，各处没显式注入时自动回退到它 —— 与 uploadURLBase 同一思路。
// 未设置（单测 / 降级启动）时为 nil，各处按「无缩略图」处理，不 panic。
var defaultThumbs *ThumbnailResolver

// SetDefaultThumbnailResolver 设置进程级默认缩略图解析器（装配期调用一次）。
func SetDefaultThumbnailResolver(r *ThumbnailResolver) { defaultThumbs = r }

// resolverOr 取有效解析器：显式注入优先，其次进程级默认。
func resolverOr(explicit *ThumbnailResolver) *ThumbnailResolver {
	if explicit != nil {
		return explicit
	}
	return defaultThumbs
}

// thumbnailNormExpr 与 migration 里建的表达式索引**必须逐字一致**，否则索引失效。
// 归一化：反斜杠转正斜杠 → 去掉前导 `/` → 去掉 `uploads/` 前缀。
//
// ⚠️ 表达式里**绝对不能出现 `?`**：GORM 把 `?` 当 SQL 占位符，
// 原来写 `'^/?uploads/'`（正则里的“可选斜杠”）会被替换成
// `'^/('<第一个参数>')uploads/'` —— 语法错误 42601，整个缩略图解析静默失败。
// 所以用 ltrim 先去掉前导斜杠，正则里就不需要“可选”了。
const thumbnailNormExpr = `regexp_replace(ltrim(replace(path, '\', '/'), '/'), '^uploads/', '')`

// Batch 批量解析缩略图。
//
// 返回 map 的 key 是**归一化后的相对路径**（与 stripToRelPath 结果一致）；
// 图片查不到上传记录（外链 / 已删除 / 非本站上传）时**不出现在 map 中**，
// 调用方取不到就当作「无缩略图」，用零值 dto.ThumbnailsDto（四档全空）。
func (r *ThumbnailResolver) Batch(ctx context.Context, urls []string) map[string]dto.ThumbnailsDto {
	out := make(map[string]dto.ThumbnailsDto, len(urls))
	if r == nil || r.db == nil || len(urls) == 0 {
		return out
	}

	// 归一化 + 去重（同一张图可能在 cover 和 images 里各出现一次）
	uniq := make([]string, 0, len(urls))
	seen := make(map[string]struct{}, len(urls))
	for _, u := range urls {
		rel := stripToRelPath(u)
		if rel == "" {
			continue
		}
		if _, ok := seen[rel]; ok {
			continue
		}
		seen[rel] = struct{}{}
		uniq = append(uniq, rel)
	}
	if len(uniq) == 0 {
		return out
	}

	for start := 0; start < len(uniq); start += thumbnailChunk {
		end := start + thumbnailChunk
		if end > len(uniq) {
			end = len(uniq)
		}
		r.queryChunk(ctx, uniq[start:end], out)
	}
	return out
}

// queryChunk 单批 IN 查询并填充 out。
func (r *ThumbnailResolver) queryChunk(ctx context.Context, rels []string, out map[string]dto.ThumbnailsDto) {
	type row struct {
		Norm   string
		Thumbs string
	}
	var rows []row
	err := r.db.WithContext(ctx).
		Model(&model.Upload{}).
		Select(thumbnailNormExpr+" AS norm, COALESCE(thumbnails::text, '') AS thumbs").
		Where(thumbnailNormExpr+" IN ?", rels).
		Scan(&rows).Error
	if err != nil {
		// 解析失败不影响主流程：调用方拿到空缩略图即可，不能因为缩略图查不到就让列表 500
		return
	}
	for _, rw := range rows {
		th := parseThumbnailsJSON(rw.Thumbs, r.cfg)
		if th.IsEmpty() {
			continue
		}
		out[rw.Norm] = th
	}
}

// parseThumbnailsJSON 解析 uploads.thumbnails jsonb 成四档 DTO。
//
// 空串 / 字面量 "null" / 空数组 / 解析失败 都返回零值（四档全空），不 panic。
// 未知的 name（配置加过新档位）忽略，不报错。
func parseThumbnailsJSON(raw string, cfg ConfigReader) dto.ThumbnailsDto {
	var out dto.ThumbnailsDto
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return out
	}
	var items []model.UploadThumbnail
	if json.Unmarshal([]byte(raw), &items) != nil {
		return out
	}
	for _, it := range items {
		url := normalizeUploadURL(cfg, it.URL)
		switch it.Name {
		case "thumb":
			out.Thumb = url
		case "small":
			out.Small = url
		case "medium":
			out.Medium = url
		case "large":
			out.Large = url
		}
	}
	return out
}

// ThumbnailsFor 便捷方法：单张图片 → 缩略图（无则零值）。
func (r *ThumbnailResolver) ThumbnailsFor(ctx context.Context, url string) dto.ThumbnailsDto {
	if url == "" {
		return dto.ThumbnailsDto{}
	}
	return r.Batch(ctx, []string{url})[stripToRelPath(url)]
}

// ThumbnailsForMany 便捷方法：多张图片 → 与入参**等长**的缩略图切片（无则零值）。
//
// 等长是为了前端按下标对齐：images[i] 的缩略图就是 images_thumbnails[i]。
// 保证不返回 nil（docs/21：数组空时 `[]` 不是 null）。
func (r *ThumbnailResolver) ThumbnailsForMany(ctx context.Context, urls []string) []dto.ThumbnailsDto {
	out := make([]dto.ThumbnailsDto, 0, len(urls))
	if len(urls) == 0 {
		return out
	}
	m := r.Batch(ctx, urls)
	for _, u := range urls {
		out = append(out, m[stripToRelPath(u)])
	}
	return out
}
