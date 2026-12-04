package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
)

// navItemDTO 的 index 口径：1-based，与 current.index 一致。
// 防的 bug：prev/next 的 index 算错（off-by-one）会让前端「第 N 篇」显示错位。
func TestNavItemDTOIndex(t *testing.T) {
	ni := repository.CollectionNavItem{
		ItemID: "item-1", ArticleID: "art-1", Title: "标题", Cover: "/uploads/a.jpg", Sort: 2,
	}
	got := navItemDTO(ni, 3)
	if got.Index != 3 {
		t.Errorf("index 应为 3，实际 %d", got.Index)
	}
	if got.ItemID != "item-1" || got.ArticleID != "art-1" || got.Title != "标题" {
		t.Errorf("字段映射错误: %+v", got)
	}
	// cover 走图片对象口径（无 cfg 时是根相对路径）
	if got.Cover.Origin == "" {
		t.Error("cover.origin 不应为空")
	}
}

// ArticleCollectionDto 的 omitempty 语义：首篇无 prev、末篇无 next 时整个字段不传。
// 这里用 JSON 序列化验证（docs/21 对象规则）。
func TestCollectionNavigationOmitEmpty(t *testing.T) {
	// 只有 next（首篇）
	c := dto.ArticleCollectionDto{
		ID: "col-1", Name: "合集",
		Current:    dto.CollectionCurrentDto{ItemID: "i1", ArticleID: "a1", Index: 1},
		Navigation: dto.CollectionNavigationDto{Next: &dto.CollectionNavItemDto{ArticleID: "a2", Index: 2}},
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	if strings.Contains(s, `"prev"`) {
		t.Errorf("首篇不应出现 prev 字段: %s", s)
	}
	if !strings.Contains(s, `"next"`) {
		t.Errorf("应有 next 字段: %s", s)
	}
}
