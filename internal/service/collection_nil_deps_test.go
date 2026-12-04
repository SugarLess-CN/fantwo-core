package service

import (
	"os"
	"regexp"
	"testing"

	"go.uber.org/zap"
)

// TestBuildViewsGuardsNilTagCatRepos 锁死 F-017：BuildViews 里访问 s.tags / s.cats
// 之前**必须有判空守卫**。
//
// 为什么用源码静态断言而不是跑一次 BuildViews：
// repo 层的共同前置条件是 db != nil（`r.db.WithContext(...)` 对 nil db 必 panic），
// go.mod 没有 sqlite 驱动、无法在单测造真库。跑 BuildViews 会先死在 ArticleTagMap
// 的 db=nil 上，到不了 tags/cats 那两段 —— 测不到目标缺陷。
// 故静态检查「守卫是否存在」，与 TestCatalogComplete 用 AST 查 i18n 缺文案同思路。
//
// 历史缺陷：CollectionService.buildArticleViewsFor 手工造 `&ArticleService{repo, log}`，
// tags/cats 为 nil；BuildViews 无判空 → nil receiver panic
// → GET /collection/{id}/items 恒 500（线上实测三次，栈顶 CategoryRepository.FindByIDs(0x0,...)）。
func TestBuildViewsGuardsNilTagCatRepos(t *testing.T) {
	src, err := os.ReadFile("article_view.go")
	if err != nil {
		t.Fatalf("读 article_view.go 失败: %v", err)
	}
	text := string(src)

	for _, field := range []string{"tags", "cats"} {
		// 该字段的 FindByIDs 调用必须存在（否则本测试失去意义）
		call := regexp.MustCompile(`s\.` + field + `\.FindByIDs\(`)
		if !call.MatchString(text) {
			t.Fatalf("article_view.go 里找不到 s.%s.FindByIDs 调用 —— "+
				"实现已变，请同步更新本测试", field)
		}
		// 且必须有对应的判空守卫
		guard := regexp.MustCompile(`s\.` + field + `\s*!=\s*nil`)
		if !guard.MatchString(text) {
			t.Errorf("BuildViews 缺少 `s.%s != nil` 守卫 —— 调用方漏注入时会 "+
				"nil receiver panic，接口 500（F-017 回归）", field)
		}
	}
}

// TestCollectionServiceHoldsArticleServicePointer 断言注入的是**指针**。
//
// 为什么这条重要：装配顺序是先 SetArticleService(articleSvc)，
// 之后路由层才 BindImageResolver / BindConfigReader 往 articleSvc 上挂 thumbs/cfg。
// 若这里存的是拷贝而非指针，那些后续注入合集就看不到 ——
// 表现为合集里的图片不拼域名、没有缩略图。
func TestCollectionServiceHoldsArticleServicePointer(t *testing.T) {
	cs := NewCollectionService(nil, nil, zap.NewNop())
	if cs.artSvc != nil {
		t.Fatal("未注入时 artSvc 应为 nil")
	}
	full := &ArticleService{log: zap.NewNop()}
	cs.SetArticleService(full)
	if cs.artSvc != full {
		t.Fatal("SetArticleService 必须持有传入指针，不能拷贝")
	}
	full.SetConfigReader(nil)
	full.SetImageResolver(nil)
	if cs.artSvc != full {
		t.Fatal("后续注入后指针关系被破坏")
	}
}
