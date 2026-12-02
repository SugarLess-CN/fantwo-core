package dto

// ThumbnailsDto 图片的缩略图集合（2026-12-02 用户指定：所有返回图片的地方都带一个缩略图对象）。
//
// 四档规格与上传流水线一致（`upload_thumbnail_specs` 配置，默认值见下），
// 名称为缩略图的**长边像素**：
//
//	thumb  200  —— 列表小图 / 头像位
//	small  480  —— 卡片
//	medium 1024 —— 详情页
//	large  1920 —— 大图查看
//
// 约定（docs/21）：四个字段都是**值类型、不加 omitempty**。
// 图片没有缩略图（外链、压缩关闭、视频等）时全部为 `""`，不是 null 也不是缺字段。
// 前端判空只需看 `large == ""`。
//
// URL 一律是**绝对地址**（已拼 upload_url），与主图字段口径一致。
type ThumbnailsDto struct {
	// Thumb 长边 200px 缩略图（列表小图 / 头像位）。
	Thumb string `json:"thumb" example:"https://cdn.example.com/uploads/2026/11/25/abc-thumb.jpg"`
	// Small 长边 480px 缩略图（卡片）。
	Small string `json:"small" example:"https://cdn.example.com/uploads/2026/11/25/abc-small.jpg"`
	// Medium 长边 1024px 缩略图（详情页）。
	Medium string `json:"medium" example:"https://cdn.example.com/uploads/2026/11/25/abc-medium.jpg"`
	// Large 长边 1920px 缩略图（大图查看）。
	Large string `json:"large" example:"https://cdn.example.com/uploads/2026/11/25/abc-large.jpg"`
}

// IsEmpty 四档全空 = 该图片没有缩略图（外链 / 压缩关闭 / 视频等）。
func (t ThumbnailsDto) IsEmpty() bool {
	return t.Thumb == "" && t.Small == "" && t.Medium == "" && t.Large == ""
}
