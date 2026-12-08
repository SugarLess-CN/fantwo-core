// 评论域（content）对外契约：响应实体 + 请求体 + 动作结果。
//
// 空值口径同 docs/21：字符串值类型（空即 ""）、数组初始化（空即 []）、
// 对象与时间用指针 + omitempty（空即不传）。**不输出 null。**
package dto

import "time"

// CommentArticleBriefDto 评论内嵌的文章精简视图（「我的评论」卡片 / 评论通知定位文章）。
//
// 刻意**只到 card 需要的粒度**（id/title/cover/summary/author_id/category），
// 不复用 ArticleDto —— 后者 38 个字段、含正文与互动态，评论列表里每条都带一份会让响应爆掉。
type CommentArticleBriefDto struct {
	ID       string            `json:"id" example:"64b59ed4-1a2b-4c3d-8e9f-0123456789ab"`
	Title    string            `json:"title" example:"我的第一篇作品"`
	Cover    string            `json:"cover" example:"https://cdn.example.com/cover.jpg"`
	Summary  string            `json:"summary" example:"一句话摘要"`
	AuthorID string            `json:"author_id" example:"9f1d2e34-5678-4abc-9def-0123456789ab"`
	Category *CategoryBriefDto `json:"category,omitempty"`

	// Images 文章图片（2026-12-04 用户指定）：作者上传的 images 优先，
	// 为空时从正文 content 的 <img> 标签兜底提取。空时输出 []（docs/21 数组规则）。
	//
	// 与 ArticleDto.Images 同口径 —— 每项是 {origin,large,medium,small} 图片对象。
	// 前端评论卡片可据此显示缩略图，不必再单独请求文章详情。
	Images []ImageDto `json:"images"`
}

// CommentParentBriefDto 被回复评论的精简视图（回复列表显示「回复 @某某」）。
//
// **刻意不嵌 article、不嵌 replies**：parent 里再带 article 会让「评论→父评论→文章→评论」
// 无限递归且响应指数膨胀；这里只给「谁、说了什么、什么时候」。
type CommentParentBriefDto struct {
	ID        string     `json:"id" example:"5c6d7e8f-0000-4a1b-9c2d-000000000003"`
	Content   string     `json:"content" example:"拍得真好"`
	AuthorID  string     `json:"author_id" example:"9f1d2e34-5678-4abc-9def-0123456789ab"`
	Author    *AuthorDto `json:"author,omitempty"`
	CreatedAt time.Time  `json:"created_at" example:"2026-11-25T10:00:00Z"`
}

// CommentDto 评论对外视图（service.CommentView）。
//
// 一级评论带 replies（二级回复，已组树）；replies 恒为数组，无回复时是 [] 不是 null。
// 递归结构是**故意的** —— 原 NestJS 的评论树也是自引用（CommentDto.replies: CommentDto[]）。
type CommentDto struct {
	ID      string     `json:"id" example:"5c6d7e8f-0000-4a1b-9c2d-000000000003"`
	Content string     `json:"content" example:"拍得真好"`
	Images  []ImageDto `json:"images"`

	Likes      int    `json:"likes" example:"2"`
	ReplyCount int    `json:"reply_count" example:"0"`
	Floor      int    `json:"floor" example:"1"`
	IsPinned   bool   `json:"is_pinned" example:"false"`
	Status     string `json:"status" example:"PUBLISHED"`

	AuthorID  string     `json:"author_id" example:"9f1d2e34-5678-4abc-9def-0123456789ab"`
	Author    *AuthorDto `json:"author,omitempty"`
	ArticleID string     `json:"article_id" example:"64b59ed4-1a2b-4c3d-8e9f-0123456789ab"`

	// Article 内嵌文章精简视图（读接口填充；写接口只回本体，不带内嵌）。
	Article *CommentArticleBriefDto `json:"article,omitempty"`
	// Parent 被回复的评论（仅回复有值；一级评论不传该字段）。
	Parent *CommentParentBriefDto `json:"parent,omitempty"`

	// 被回复的评论 ID / 楼层根评论 ID；一级评论两者均为 ""。
	ParentID string `json:"parent_id" example:""`
	RootID   string `json:"root_id" example:""`

	IsLiked bool `json:"is_liked" example:"false"`

	Replies []CommentDto `json:"replies"`

	CreatedAt time.Time `json:"created_at" example:"2026-11-25T10:00:00Z"`
	UpdatedAt time.Time `json:"updated_at" example:"2026-11-25T10:00:00Z"`
}

// CommentPinResultDto 设置 / 取消评论置顶结果。
type CommentPinResultDto struct {
	ID       string `json:"id" example:"5c6d7e8f-0000-4a1b-9c2d-000000000003"`
	IsPinned bool   `json:"is_pinned" example:"true"`
}

// CommentLikeResultDto 评论点赞结果（切换语义：已赞则取消）。
type CommentLikeResultDto struct {
	IsLiked bool `json:"is_liked" example:"true"`
}

// ---------------------------------------------------------------------------
// 评论请求体
//
// 与 service 层同名结构一一对应（handler 实际绑定 service 那份）；改字段两处同步。
// ---------------------------------------------------------------------------

// CreateCommentRequest 创建评论请求体（service.CreateCommentRequest）。
//
// images 兼容「单个字符串 / 字符串数组」两种入参（service.StringList），文档按数组声明。
type CreateCommentRequest struct {
	Content   string   `json:"content" binding:"required" example:"拍得真好"`
	ArticleID string   `json:"article_id" binding:"required" example:"64b59ed4-1a2b-4c3d-8e9f-0123456789ab"`
	ParentID  string   `json:"parent_id" example:"5c6d7e8f-0000-4a1b-9c2d-000000000003"`
	Images    []string `json:"images"`
}

// UpdateCommentRequest 更新评论请求体（isPinned 仅文章作者或管理员可设）。
type UpdateCommentRequest struct {
	Content  *string  `json:"content" example:"改后的评论"`
	Images   []string `json:"images"`
	IsPinned *bool    `json:"is_pinned" example:"false"`
}

// SetCommentPinRequest 置顶评论请求体（必填 isPinned）。
type SetCommentPinRequest struct {
	IsPinned bool `json:"is_pinned" binding:"required" example:"true"`
}
