package service

import (
	"context"

	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"go.uber.org/zap"
)

// normalizeImageList 批量规范化图片 URL 列表（拼 upload_url 域名；空值原样跳过）。
func (s *ArticleService) normalizeImageList(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, u := range raw {
		out = append(out, normalizeUploadURL(s.cfg, u))
	}
	return out
}

// BuildViews 把实体批量组装为视图（避免逐条查询造成的 N+1）。
//
// withContent=false 时省略 content 字段（列表场景减包体）；
// 跨域信息（作者、分类）在解析器/仓储缺失时静默降级，不影响主流程。
func (s *ArticleService) BuildViews(ctx context.Context, rows []model.Article, actor Actor, withContent bool) []ArticleView {
	out := make([]ArticleView, 0, len(rows))
	if len(rows) == 0 {
		return out
	}

	ids := make([]string, 0, len(rows))
	catIDs := make([]string, 0, len(rows))
	authorIDs := make([]string, 0, len(rows))
	seenCat := map[string]bool{}
	seenAuthor := map[string]bool{}
	for _, r := range rows {
		ids = append(ids, r.ID)
		if r.CategoryID != nil && !seenCat[*r.CategoryID] {
			seenCat[*r.CategoryID] = true
			catIDs = append(catIDs, *r.CategoryID)
		}
		if r.AuthorID != nil && !seenAuthor[*r.AuthorID] {
			seenAuthor[*r.AuthorID] = true
			authorIDs = append(authorIDs, *r.AuthorID)
		}
	}

	// 标签：文章→标签 ID→标签实体
	tagMap := map[string][]string{}
	if m, err := s.repo.ArticleTagMap(ctx, ids); err == nil {
		tagMap = m
	} else {
		s.log.Warn("批量查询文章标签失败", zap.Error(err))
	}
	allTagIDs := make([]string, 0)
	seenTag := map[string]bool{}
	for _, list := range tagMap {
		for _, tid := range list {
			if !seenTag[tid] {
				seenTag[tid] = true
				allTagIDs = append(allTagIDs, tid)
			}
		}
	}
	tagEntity := map[string]model.Tag{}
	// s.tags 判空（2026-12-04 F-017）：BuildViews 被多处复用，调用方若漏注入
	// tags 仓储，这里会 nil receiver panic → 整个接口 500。降级为「标签不内嵌」，
	// 文章主体照常返回 —— 与 authors/thumbs 的 nil 安全口径一致。
	if s.tags != nil && len(allTagIDs) > 0 {
		if tags, err := s.tags.FindByIDs(ctx, allTagIDs); err == nil {
			for _, t := range tags {
				tagEntity[t.ID] = t
			}
		}
	}

	// 分类
	catEntity := map[string]model.Category{}
	// s.cats 判空（同上）：合集条目视图曾因此 panic，见 F-017。
	if s.cats != nil && len(catIDs) > 0 {
		if cats, err := s.cats.FindByIDs(ctx, catIDs); err == nil {
			for _, c := range cats {
				catEntity[c.ID] = c
			}
		}
	}

	// 作者（跨域，可缺省）
	authorMap := map[string]AuthorBrief{}
	if s.authors != nil && len(authorIDs) > 0 {
		if m, err := s.authors.ResolveAuthors(ctx, authorIDs, actor.UserID); err == nil {
			authorMap = m
		} else {
			s.log.Warn("批量解析作者信息失败", zap.Error(err))
		}
	}

	// 互动状态
	liked, _ := s.repo.LikedSet(ctx, actor.UserID, ids)
	favorited, _ := s.repo.FavoritedSet(ctx, actor.UserID, ids)
	disliked, _ := s.repo.DislikedSet(ctx, actor.UserID, ids)

	// 表情统计与当前用户表态（批量，避免列表页 N+1）。
	// 查不到时给「全 0 对象」+ ""，绝不留给 nil map 被序列化成 null（docs/21）。
	rStats, _ := s.repo.ReactionStatsMap(ctx, ids)
	rMine, _ := s.repo.ReactionSet(ctx, actor.UserID, ids)

	// 下载资源（对齐原 article.downloads）：一次批量查，避免列表页 N+1。
	dlMap := map[string][]model.Download{}
	if m, err := s.repo.FindDownloadsByArticles(ctx, ids); err == nil {
		dlMap = m
	} else {
		s.log.Warn("批量查询下载资源失败", zap.Error(err))
	}

	for _, r := range rows {
		// 空值口径（docs/21）：字符串指针 → 值（空即 ""）、数组初始化（空即 []）、
		// 对象与时间保持指针 + omitempty（空即整个字段不传）。
		v := ArticleView{
			ID:                r.ID,
			Title:             r.Title,
			RequireLogin:      r.RequireLogin,
			RequireFollow:     r.RequireFollow,
			RequirePayment:    r.RequirePayment,
			RequireMembership: r.RequireMembership,
			ListRequireLogin:  r.ListRequireLogin,
			ViewPrice:         r.ViewPrice,
			Type:              r.Type,
			// images 为空时用正文 <img> 兜底（2026-12-04 用户指定）。
			// 只在为空时兜底 —— 作者显式上传的 images 优先。
			// r.Content 在列表查询里也有值（全字段 Find），只是 withContent=false 时
			// 不赋给 DTO 的 content 字段，所以列表页同样能提图。
			Images:            imagesOrContentImages(s.cfg, ParseImagesList(r.Images), strOrEmpty(r.Content)),
			VideoURL:          normalizeUploadURL(s.cfg, strOrEmpty(r.VideoURL)),
			Cover:             imageOf(s.cfg, strOrEmpty(r.Cover)),
			Summary:           strOrEmpty(r.Summary),
			Sort:              r.Sort,
			Views:             r.Views,
			Likes:             r.Likes,
			FavoriteCount:     r.FavoriteCount,
			CommentCount:      r.CommentCount,
			Shares:            r.Shares,
			IsFeatured:        r.IsFeatured,
			FeaturedAt:        r.FeaturedAt,
			IsPinnedOnProfile: r.IsPinnedOnProfile,
			PinnedAt:          r.PinnedAt,
			Status:            r.Status,
			AuthorID:          strOrEmpty(r.AuthorID),
			CategoryID:        strOrEmpty(r.CategoryID),
			Tags:              make([]TagBrief, 0, len(tagMap[r.ID])),
			ActivityID:        strOrEmpty(r.ActivityID),
			AllowReprint:      r.AllowReprint,
			IsLiked:           liked[r.ID],
			IsFavorited:       favorited[r.ID],
			IsDisliked:        disliked[r.ID],
			CreatedAt:         r.CreatedAt,
			UpdatedAt:         r.UpdatedAt,
			// 下载资源：空时 []，不是 null（docs/21 §一 规则 ②）。
			Downloads: fromDownloadModels(dlMap[r.ID]),
			// 表情统计：空时是全 0 对象；user_reaction 空时是 ""（都不是 null）。
			ReactionStats: orEmptyReactionStats(rStats[r.ID]),
			UserReaction:  rMine[r.ID],
			// download_count 对齐原版 @AfterLoad：等于 downloads 数组长度，动态计算不入库。
			DownloadCount: len(dlMap[r.ID]),
		}
		if withContent {
			v.Content = strOrEmpty(r.Content)
		}

		// 标签
		for _, tid := range tagMap[r.ID] {
			if t, ok := tagEntity[tid]; ok {
				v.Tags = append(v.Tags, TagBrief{ID: t.ID, Name: t.Name, Cover: normalizeUploadURL(s.cfg, strOrEmpty(t.Cover))})
			}
		}
		// 分类
		if r.CategoryID != nil {
			if c, ok := catEntity[*r.CategoryID]; ok {
				v.Category = &CategoryBrief{
					ID:     c.ID,
					Name:   c.Name,
					Link:   strOrEmpty(c.Link),
					Avatar: normalizeUploadURL(s.cfg, strOrEmpty(c.Avatar)),
					Status: c.Status,
				}
			}
		}
		// 作者
		if r.AuthorID != nil {
			if a, ok := authorMap[*r.AuthorID]; ok {
				brief := authorBriefDto(a, s.cfg)
				v.Author = &brief
			}
		}

		out = append(out, v)
	}
	// 缩略图：所有 cover + images 收齐后**一次批量查询**（禁止在循环里逐图查）。
	s.attachImages(ctx, out)
	// 合集导航：整页固定 3 次查询（2026-12-03 用户指定，列表与详情共用）。
	s.attachCollections(ctx, out)
	return out
}

// attachImages 批量填充封面 / 图片数组 / 作者头像的缩略图尺寸（整页一次查询）。
//
// 设计要点：
//   - 一次 Batch 覆盖整页所有图（cover + images + 作者头像），避免 N+1；
//   - images 每项都是对象（origin + large/medium/small），与图片数量一一对应；
//   - origin 已在 BuildViews 里填好，这里只补尺寸（查不到就保持只有 origin）。
func (s *ArticleService) attachImages(ctx context.Context, views []ArticleView) {
	r := imageResolverOr(s.thumbs)
	if r == nil || len(views) == 0 {
		return
	}
	urls := make([]string, 0, len(views)*3)
	for i := range views {
		if views[i].Cover.Origin != "" {
			urls = append(urls, views[i].Cover.Origin)
		}
		for _, im := range views[i].Images {
			// 外链跳过（2026-12-04）：正文提取的图可能是外站地址，
			// 本站 uploads 表没有它的记录，且 Batch 内部会把绝对 URL 剥成
			// 相对路径再拼本站域名 —— 外链会被错误本地化成 404。
			if im.Origin != "" && !isExternalURLWith(s.cfg, im.Origin) {
				urls = append(urls, im.Origin)
			}
		}
		// 作者头像顺带解析：与文章图同一批，省一半 SQL。
		if views[i].Author != nil && views[i].Author.Avatar.Origin != "" {
			urls = append(urls, views[i].Author.Avatar.Origin)
		}
	}
	if len(urls) == 0 {
		return
	}
	m := r.Batch(ctx, urls)
	for i := range views {
		if views[i].Cover.Origin != "" {
			views[i].Cover = m[stripToRelPath(views[i].Cover.Origin)]
		}
		for j := range views[i].Images {
			if views[i].Images[j].Origin != "" && !isExternalURLWith(s.cfg, views[i].Images[j].Origin) {
				views[i].Images[j] = m[stripToRelPath(views[i].Images[j].Origin)]
			}
		}
		if views[i].Author != nil && views[i].Author.Avatar.Origin != "" {
			views[i].Author.Avatar = m[stripToRelPath(views[i].Author.Avatar.Origin)]
		}
	}
}

// orEmptyReactionStats 合并「全 0 底」与「真实计数」。
//
// 无论传入 nil 还是部分键，返回的都是 7 键齐全的对象 —— 前端不必做存在性判断。
func orEmptyReactionStats(actual map[string]int) map[string]int {
	stats := emptyReactionStats()
	for k, v := range actual {
		stats[k] = v
	}
	return stats
}

// emptyReactionStats 全 0 表情统计对象（7 个固定键）。
//
// 为什么必须是「全 0 对象」而不是空 map / nil：
//   - nil map 会被 json.Marshal 输出 null，违反 docs/21「对外 JSON 不许出现 null」；
//   - 空 map {} 虽然合法，但前端 `stats.like` 会拿到 undefined，
//     而契约是「键固定为 like/love/haha/wow/sad/angry/dislike」。
//
// 对齐原版 article-presentation.service.ts:380 buildEmptyReactionStats()。
func emptyReactionStats() map[string]int {
	return map[string]int{
		model.ReactionLike:    0,
		model.ReactionLove:    0,
		model.ReactionHaha:    0,
		model.ReactionWow:     0,
		model.ReactionSad:     0,
		model.ReactionAngry:   0,
		model.ReactionDislike: 0,
	}
}
