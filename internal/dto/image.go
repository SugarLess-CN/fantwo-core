package dto

// ImageDto 带缩略图的图片对象（2026-12-02 用户指定）。
//
// 设计变更：缩略图**内嵌进原图片字段**，不再单开 `xxx_thumbnails` 字段。
// 即：
//
//	cover  : "https://…/a.jpg"           →  {"origin":"https://…/a.jpg","large":"…","medium":"…","small":"…"}
//	images : ["https://…/a.jpg", …]      →  [{"origin":…,"large":…,"medium":…,"small":…}, …]
//
// 四档取值：
//
//	origin —— 原图（对外绝对地址，等价于改造前该字段里的那个字符串）
//	large  —— 长边 1920
//	medium —— 长边 1024
//	samll  —— 长边 480
//
// ⚠️ 注意上传流水线还有一档 `thumb`(200)，**本对象不暴露**（用户指定只要 origin/large/medium/small）；
// 需要小图的场景用 small。
//
// 约定（docs/21）：
//   - 四个字段都是值类型、不加 omitempty —— 没有图片时全为 ""（不输出 null）；
//   - 判定「没有图片」只看 `origin == ""`（见 IsEmpty），尺寸字段可能为空但 origin 不会误判。
type ImageDto struct {
	// Origin 原图绝对地址（空 = 该位置没有图片）。
	Origin string `json:"origin" example:"https://cdn.example.com/uploads/2026/11/25/abc.jpg"`
	// Large 长边 1920px 缩略图。
	Large string `json:"large" example:"https://cdn.example.com/uploads/2026/11/25/abc-large.jpg"`
	// Medium 长边 1024px 缩略图。
	Medium string `json:"medium" example:"https://cdn.example.com/uploads/2026/11/25/abc-medium.jpg"`
	// Small 长边 480px 缩略图。
	Small string `json:"small" example:"https://cdn.example.com/uploads/2026/11/25/abc-small.jpg"`
}

// IsEmpty 该位置没有图片（origin 为空）。
func (i ImageDto) IsEmpty() bool { return i.Origin == "" }
