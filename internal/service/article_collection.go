package service

import (
	"context"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"go.uber.org/zap"
)

// attachCollections 批量填充文章的合集导航（2026-12-03 用户指定）。
//
// 语义对齐原仓库 article.service.ts:1224-1295：
//   - 只认**作者本人**创建的合集（别人收藏这篇文章不算）；
//   - 同一文章在作者的多个合集里时，取 created_at 最新的那个；
//   - 导航只含**已发布**文章（草稿/待审核不出现，否则点下一篇会 403）；
//   - 排序 sort ASC, created_at DESC（阅读顺序），与列表页的 sort DESC 相反；
//   - 首篇无 prev、末篇无 next（指针 + omitempty，整个字段不传）。
//
// 性能：整页固定 3 次查询（候选项 IN / 合集 IN / 导航项 IN+JOIN），不随文章数增长。
// 任一环节失败只记日志、跳过该文章的 collection 字段，不影响文章主流程。
func (s *ArticleService) attachCollections(ctx context.Context, views []ArticleView) {
	if s.collections == nil || len(views) == 0 {
		return
	}

	// ① 收集文章 ID（只处理有作者的；无作者的文章不可能有「作者的合集」）
	articleIDs := make([]string, 0, len(views))
	for i := range views {
		if views[i].ID != "" && views[i].AuthorID != "" {
			articleIDs = append(articleIDs, views[i].ID)
		}
	}
	if len(articleIDs) == 0 {
		return
	}

	// ② 一次 IN 查所有候选合集项（created_at DESC），内存里按 (article_id, user_id=author_id) 取最新
	candidates, err := s.collections.AuthorCollectionItemsBatch(ctx, articleIDs)
	if err != nil {
		s.log.Warn("批量查询文章合集项失败", zap.Error(err))
		return
	}
	// authorOf 用于校验「合集项的 user_id 必须是文章作者」
	authorOf := make(map[string]string, len(views))
	for i := range views {
		authorOf[views[i].ID] = views[i].AuthorID
	}
	// picked[articleID] = 该作者最新的合集项（candidates 已按 created_at DESC，首次命中即最新）
	picked := make(map[string]model.CollectionItem, len(articleIDs))
	for _, it := range candidates {
		if authorOf[it.ArticleID] != it.UserID {
			continue // 别人收藏的，跳过
		}
		if _, ok := picked[it.ArticleID]; !ok {
			picked[it.ArticleID] = it
		}
	}
	if len(picked) == 0 {
		return
	}

	// ③ 一次 IN 查涉及的合集
	colIDs := make([]string, 0, len(picked))
	seenCol := make(map[string]bool, len(picked))
	for _, it := range picked {
		if !seenCol[it.CollectionID] {
			seenCol[it.CollectionID] = true
			colIDs = append(colIDs, it.CollectionID)
		}
	}
	cols, err := s.collections.ByIDs(ctx, colIDs)
	if err != nil {
		s.log.Warn("批量查询合集失败", zap.Error(err))
		return
	}

	// ④ 一次 IN+JOIN 查各合集的已发布导航项
	navItems, err := s.collections.PublishedNavItemsBatch(ctx, colIDs)
	if err != nil {
		s.log.Warn("批量查询合集导航项失败", zap.Error(err))
		return
	}

	// ⑤ 组装：定位当前文章 → 取前后项
	for i := range views {
		it, ok := picked[views[i].ID]
		if !ok {
			continue
		}
		col, ok := cols[it.CollectionID]
		if !ok {
			continue
		}
		items := navItems[it.CollectionID]
		curIdx := -1
		for j, ni := range items {
			if ni.ItemID == it.ID {
				curIdx = j
				break
			}
		}
		// 当前文章不在已发布导航里（例如它自己刚被下架）→ 不给导航，避免误导
		if curIdx < 0 {
			continue
		}

		out := &dto.ArticleCollectionDto{
			ID:          col.ID,
			Name:        col.Name,
			Description: strOrEmpty(col.Description),
			Avatar:      imageOf(s.cfg, strOrEmpty(col.Avatar)),
			Cover:       imageOf(s.cfg, strOrEmpty(col.Cover)),
			IsPublic:    col.IsPublic,
			ItemCount:   col.ItemCount,
			Views:       col.Views,
			CreatedAt:   col.CreatedAt.Format(time.RFC3339),
			UpdatedAt:   col.UpdatedAt.Format(time.RFC3339),
			Current: dto.CollectionCurrentDto{
				ItemID:    it.ID,
				ArticleID: it.ArticleID,
				Index:     curIdx + 1,
				Sort:      it.Sort,
			},
		}
		if curIdx > 0 {
			out.Navigation.Prev = navItemDTO(items[curIdx-1], curIdx) // index = curIdx（1-based 的前一项）
		}
		if curIdx < len(items)-1 {
			out.Navigation.Next = navItemDTO(items[curIdx+1], curIdx+2)
		}
		views[i].Collection = out
	}
}

// navItemDTO 导航项 → DTO（cover 走全站图片对象口径）。
func navItemDTO(ni repository.CollectionNavItem, index int) *dto.CollectionNavItemDto {
	return &dto.CollectionNavItemDto{
		ItemID:    ni.ItemID,
		ArticleID: ni.ArticleID,
		Title:     ni.Title,
		Cover:     imageOf(nil, ni.Cover),
		Index:     index,
	}
}
