package service

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// F-022 回归防线：合集是**作者对作品的编排**，不是浏览者的收藏。
//
// 用户 2026-12-10 澄清架构：
//
//	「合集是由作者设置的，点赞收藏是浏览者看的。
//	  对于作品来说，它只能被作者设置到合集里，
//	  但可以被无数个浏览者放到自己的点赞和收藏里。」
//
// 改前 CheckArticle / ArticleCollectionInfo 查的是
// UserCollectionsContaining(**actor**.UserID, ...) ——「访客自己的合集」，
// 导致：① 游客 401（文章详情页因此挂）② 登录的非作者用户恒拿到空列表。
//
// 这两个断言用源码静态分析而非跑库：repo 层前置条件是 db!=nil，
// go.mod 无 sqlite 驱动，真跑会先死在 DB 上，到不了目标逻辑。

func collectionFuncBody(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile("collection.go")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "collection.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != name || fd.Recv == nil || fd.Body == nil {
			continue
		}
		var b strings.Builder
		if err := printer.Fprint(&b, token.NewFileSet(), fd.Body); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	t.Fatalf("找不到 CollectionService.%s", name)
	return ""
}

// TestCollectionInfoUsesAuthorNotViewer 两个查询端点必须按**作者**查，且不得拒绝匿名。
func TestCollectionInfoUsesAuthorNotViewer(t *testing.T) {
	for _, fn := range []string{"CheckArticle", "ArticleCollectionInfo"} {
		t.Run(fn, func(t *testing.T) {
			body := collectionFuncBody(t, fn)

			// ① 必须走作者口径
			if !strings.Contains(body, "AuthorCollectionsContaining") {
				t.Errorf("%s 未使用 AuthorCollectionsContaining —— 合集归属必须按文章作者查", fn)
			}
			// ② 不得再用访客口径（那会把「别人的收藏」当成作者编排）
			if strings.Contains(body, "UserCollectionsContaining") {
				t.Errorf("%s 仍在用 UserCollectionsContaining(actor.UserID) —— 语义错误", fn)
			}
			// ③ 不得拒绝匿名：合集归属与访客是谁无关
			if strings.Contains(body, "actor.Anonymous()") {
				t.Errorf("%s 仍在拒绝匿名访问 —— 游客也该看得到文章的合集归属", fn)
			}
			// ④ 必须先取作者
			if !strings.Contains(body, "authorOfArticle") {
				t.Errorf("%s 未调用 authorOfArticle 取文章作者", fn)
			}
		})
	}
}

// TestAuthorCollectionsRepoDoubleCheck repo 层必须双重校验归属。
//
// collections.user_id 与 collection_items.user_id **都**要等于作者 ——
// 与 T-47 的 attachCollections 同口径，防历史脏数据里
// 「别人的合集引用了这篇文章」被误当成作者编排。
func TestAuthorCollectionsRepoDoubleCheck(t *testing.T) {
	src, err := os.ReadFile("../repository/collection.go")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "collection.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var body string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "AuthorCollectionsContaining" || fd.Body == nil {
			continue
		}
		var b strings.Builder
		if err := printer.Fprint(&b, token.NewFileSet(), fd.Body); err != nil {
			t.Fatal(err)
		}
		body = b.String()
	}
	if body == "" {
		t.Fatal("找不到 AuthorCollectionsContaining")
	}
	// 外层：合集归属作者
	if !strings.Contains(body, "user_id = ?") {
		t.Error("缺外层 collections.user_id 校验")
	}
	// 内层：放入动作的执行者也是作者
	if !strings.Contains(body, "article_id = ? AND user_id = ?") {
		t.Error("缺内层 collection_items 的 (article_id, user_id) 双重校验 —— 会混入别人收藏的项")
	}
}
