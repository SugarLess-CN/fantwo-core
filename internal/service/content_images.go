package service

import (
	"html"
	"regexp"
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
)

// 从正文 HTML 提取图片（2026-12-04 用户指定）。
//
// # 需求
//
// 用户：「comment.article.images 和 article.images 从正文匹配的做一下，
// 从 content 字段的 img 标签中提取图片」
// 「如果 article 类型的文章 images 没有东西就放进去；comment.article 也弄一下，
// 我看有 cover 的倒是还好，没有的就只有空了」。
//
// 语义：**兜底**，不是覆盖 —— 只在 images 为空时才用正文里的图。
// 作者显式上传的 images 优先（那是他挑选的作品图，正文图可能含表情包/示意图）。
//
// # 为什么原仓库没有
//
// 原 NestJS 的 article-presentation.service.ts 只处理 article.images 字段本身
// （split(",") 或 ImageObject[]），不从 content 提图。这是本次新增能力。

// imgSrcRe 匹配 <img ... src="..."> 的 src 值。
//
// 三种引号形态都支持：双引号 / 单引号 / 无引号（HTML5 允许）。
// 用 (?is) 让 . 跨行且忽略大小写 —— 富文本编辑器常输出换行的属性列表。
// 非贪婪 [^>]*? 保证不越过当前标签的 >。
var imgSrcRe = regexp.MustCompile(`(?is)<img\b[^>]*?\bsrc\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// dataSrcRe 匹配懒加载属性 data-src / data-original（富文本编辑器与懒加载库常用）。
//
// 为什么要支持：很多编辑器输出 <img src="占位图" data-src="真实图">，
// 只取 src 会拿到 1x1 透明占位图。真实地址在 data-src 里。
var dataSrcRe = regexp.MustCompile(`(?is)<img\b[^>]*?\bdata-(?:src|original)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// imgClassRe 取 <img> 的 class 属性值（用于识别表情包）。
var imgClassRe = regexp.MustCompile(`(?is)\bclass\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

// isEmojiTag 判断该 <img> 是否是**表情包**而非作品图（2026-12-08 用户指定）。
//
// 用户：「过滤标签的时候要注意过滤表情包，他的 class 名称为 ql-emoji」。
//
// 依据：原仓库 html-summary.util.ts:30 用的是 `\bql-emoji-embed__img\b` ——
// Quill 编辑器插入表情时打的 class。用户说的 ql-emoji 是它的**前缀**，
// 故按前缀匹配整个家族（ql-emoji / ql-emoji-embed__img / ql-emoji-xxx），
// 而不是只认某一个完整名，避免漏掉变体。
//
// 为什么必须过滤：表情包是正文里的装饰性小图（几十像素），
// 混进 images 会让评论卡片/文章列表的缩略图位显示一个表情，而不是作品图。
func isEmojiTag(tag string) bool {
	m := imgClassRe.FindStringSubmatch(tag)
	if m == nil {
		return false
	}
	classes := strings.ToLower(firstNonEmptyGroup(m))
	for _, c := range strings.Fields(classes) {
		// 前缀匹配：ql-emoji 本身与所有 ql-emoji-* 变体
		if strings.HasPrefix(c, "ql-emoji") {
			return true
		}
	}
	return false
}

// ExtractImagesFromContent 从正文 HTML 按出现顺序提取图片地址（去重、去空、跳过占位图）。
//
// 返回值是**原始地址**（可能是相对路径 /uploads/... 或绝对 URL），
// 调用方负责走 imagesOf / normalizeUploadURL 拼域名与解析缩略图。
//
// 规则：
//   - 优先 data-src / data-original（懒加载真实地址），同一标签没有才用 src
//   - HTML 实体反转义（&amp; → &，富文本存库时常被转义）
//   - 跳过 data: URI（内联 base64 占位图，不是可访问的资源地址）
//   - 跳过明显的占位图（1x1 透明 gif/png、blank/spacer/placeholder 命名）
//   - **跳过表情包**（class 含 ql-emoji* —— Quill 编辑器插入的表情，非作品图）
//   - 按首次出现顺序去重（同一张图在正文里出现多次只算一张）
func ExtractImagesFromContent(content string) []string {
	if content == "" {
		return nil
	}
	// 快速短路：没有 <img 就不必跑正则
	if !strings.Contains(strings.ToLower(content), "<img") {
		return nil
	}

	out := make([]string, 0, 8)
	seen := make(map[string]struct{}, 8)

	// 先按标签切分，逐个标签内取值 —— 避免「第 N 个 src 配到第 M 个 data-src」的错位。
	for _, tag := range imgTagRe.FindAllString(content, -1) {
		// 表情包跳过（用户 2026-12-08 指定）：class 含 ql-emoji* 的是装饰性小图，
		// 不是作品图，混进 images 会让缩略图位显示表情。
		if isEmojiTag(tag) {
			continue
		}
		url := firstNonEmptyGroup(dataSrcRe.FindStringSubmatch(tag))
		if url == "" {
			url = firstNonEmptyGroup(imgSrcRe.FindStringSubmatch(tag))
		}
		url = strings.TrimSpace(html.UnescapeString(url))
		if url == "" || !isUsableImageURL(url) {
			continue
		}
		if _, dup := seen[url]; dup {
			continue
		}
		seen[url] = struct{}{}
		out = append(out, url)
	}
	return out
}

// imgTagRe 切出每个 <img ...> 标签（含自闭合）。
var imgTagRe = regexp.MustCompile(`(?is)<img\b[^>]*>`)

// firstNonEmptyGroup 取正则捕获组里第一个非空值（三种引号形态各占一组）。
func firstNonEmptyGroup(m []string) string {
	for i := 1; i < len(m); i++ {
		if strings.TrimSpace(m[i]) != "" {
			return m[i]
		}
	}
	return ""
}

// isUsableImageURL 判断是否是可用的图片资源地址。
//
// 排除两类噪音：
//   - data: URI —— 内联 base64，通常是编辑器插的占位图，且体积巨大不适合当 images
//   - 明显的占位图文件名 —— blank/spacer/placeholder/1x1/transparent
//
// 不排除 http(s) 外链：正文里引用外站图片是合法的，前端能直接显示。
func isUsableImageURL(u string) bool {
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "data:") {
		return false
	}
	// javascript: / vbscript: 等伪协议不是图片（也是 XSS 面）
	if strings.Contains(low, "javascript:") || strings.Contains(low, "vbscript:") {
		return false
	}
	for _, noise := range []string{"1x1", "blank.", "spacer.", "placeholder.", "transparent."} {
		if strings.Contains(low, noise) {
			return false
		}
	}
	return true
}

// imagesOrFromContent images 为空时用正文提取的图兜底（2026-12-04 用户指定）。
//
// **只在为空时兜底**，不覆盖作者显式上传的 images。
// 返回原始地址切片，调用方再走 imagesOf 拼域名 + 解析缩略图。
func imagesOrFromContent(existing []string, content string) []string {
	if len(existing) > 0 {
		return existing
	}
	return ExtractImagesFromContent(content)
}

// contentImagesOf 把正文提取的地址转成图片对象，**区分外链与本站资源**。
//
// 为什么不能直接交给 imagesOf：它内部走 normalizeUploadURL → stripToRelPath，
// 而后者把**任何**绝对 URL 都当本站资源剥成相对路径再拼本站域名 ——
// 于是正文里的 https://cdn.example.com/a.png 会变成
// http://本站/uploads/a.png（实测踩到），图直接 404。
//
// 分流规则：
//   - 含 :// 的外链 → absoluteURL 原样保留（前端能直接显示外站图）
//   - 本站相对路径（/uploads/... 或 uploads/...）→ imagesOf 拼域名 + 后续解析缩略图
//
// 顺序保持与正文一致（混合外链与本站图时不打乱）。
func contentImagesOf(cfg ConfigReader, raw []string) []dto.ImageDto {
	out := make([]dto.ImageDto, 0, len(raw))
	for _, u := range raw {
		if strings.Contains(u, "://") {
			out = append(out, dto.ImageDto{Origin: absoluteURL(cfg, u)})
			continue
		}
		out = append(out, imageOf(cfg, u))
	}
	return out
}

// imagesOrContentImages 一步完成「images 为空则从正文兜底」+ 图片对象转换。
//
// existing 是作者上传的原始地址（ParseImagesList 的结果）；非空时走常规 imagesOf，
// 为空时用正文提取并走 contentImagesOf（保外链）。
func imagesOrContentImages(cfg ConfigReader, existing []string, content string) []dto.ImageDto {
	if len(existing) > 0 {
		return imagesOf(cfg, existing)
	}
	return contentImagesOf(cfg, ExtractImagesFromContent(content))
}

// isExternalURL 判断是否是**外站**绝对地址（需要原样保留，不能拼本站域名）。
//
// 为什么不能只判 "://"：本站资源也常以绝对形式存库
// （http://testend.cerylab.com/uploads/...），那种要正常解析缩略图。
// 这里用「含协议且 host 不是本站 upload base 的 host」来判定。
//
// 无 cfg（单测/降级启动）时无法知道本站域名，退化为「含 :// 即视为外链」——
// 保守选择：宁可少解析一张本站图的缩略图，也不要把外站图改写成 404。
func isExternalURL(u string) bool { return isExternalURLWith(nil, u) }

// isExternalURLWith 带 cfg 的版本（2026-12-09）。
//
// 为什么必须能传 cfg：comment/article 各自的 s.cfg 才是本次拼 origin 用的域名来源，
// 而进程级 uploadURLBase 只是兜底。若两者不一致（或兜底尚未设置），
// 只用 uploadBaseOf(nil) 会把**本站图误判成外链**并跳过缩略图解析 ——
// 实测表现为 comment.article.images 三档全空而文章详情正常（同一批图）。
func isExternalURLWith(cfg ConfigReader, u string) bool {
	i := strings.Index(u, "://")
	if i < 0 {
		return false
	}
	// 取 host（到第一个 / 或结尾）
	rest := u[i+3:]
	host := rest
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		host = rest[:j]
	}
	base := uploadBaseOf(cfg) // 显式 cfg 优先，其次进程级兜底
	if base == "" {
		return true
	}
	if k := strings.Index(base, "://"); k >= 0 {
		bh := base[k+3:]
		if j := strings.IndexAny(bh, "/?#"); j >= 0 {
			bh = bh[:j]
		}
		return !strings.EqualFold(host, bh)
	}
	return true
}

// thumbVariantRe 匹配缩略图变体文件名后缀：{base}-{thumb|small|medium|large}.jpg
//
// 生成规则见 infra/image.go:53 `fmt.Sprintf("%s-%s.jpg", base, spec.Name)` ——
// **统一 .jpg 扩展名**，原图可能是 .png/.webp，所以归一时不能假设扩展名不变。
var thumbVariantRe = regexp.MustCompile(`(?i)-(thumb|small|medium|large)\.jpg$`)

// originPathOfThumb 把缩略图变体路径还原成「可能的原图路径」候选。
//
// # 为什么需要（2026-12-09 用户反馈「评论只有一张原图，其他图片呢」）
//
// 富文本编辑器插图时，用户常直接选**缩略图**（体积小的那张），于是正文里存的是
//
//	uploads/2026/12/03/c0/1d/c01d...660-small.jpg
//
// 而 uploads 表的 path 存的是**原图** `...660.jpg`，thumbnails jsonb 里才是各档变体。
// ImageResolver.Batch 按 path 精确匹配 → 查不到 → large/medium/small 全空，
// 前端按缩略图字段取图就只剩 origin 可用。
//
// 本函数给出候选原图路径（去掉 -small 后缀，扩展名未知故给多种），
// 调用方拿这些候选再查一次；命中则用原图记录填四档。
//
// 返回 nil 表示这不是缩略图变体路径，无需二次查询。
func originPathOfThumb(rel string) []string {
	loc := thumbVariantRe.FindStringIndex(rel)
	if loc == nil {
		return nil
	}
	base := rel[:loc[0]] // 去掉 "-small.jpg"
	// 原图扩展名未知（缩略图统一 jpg），按上传常见格式给候选。
	// 顺序即优先级：jpg 最常见，其次 png/webp。
	out := make([]string, 0, 5)
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".webp", ".gif"} {
		out = append(out, base+ext)
	}
	return out
}
