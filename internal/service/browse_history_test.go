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

// funcBody 用 AST 精确提取指定方法的源码文本。
//
// 为什么不用 strings.Index 切片：FindOne 之后紧跟 recordBrowse 定义，
// 朴素切片容易把后者也包进来 —— 于是「FindOne 是否调用 recordBrowse」的断言
// 会因为**定义本身含该标识符**而恒真，反向验证抓不到（实测踩过）。
func funcBody(t *testing.T, file, recv, name string) string {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("读 %s 失败: %v", file, err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败: %v", file, err)
	}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != name || fd.Recv == nil {
			continue
		}
		var b strings.Builder
		if err := printer.Fprint(&b, fset, fd.Body); err != nil {
			t.Fatalf("打印 %s 失败: %v", name, err)
		}
		return b.String()
	}
	t.Fatalf("找不到方法 %s", name)
	return ""
}

// TestFindOneRecordsBrowseHistory 锁死 F-019：文章详情必须自动记录浏览历史。
//
// 历史缺陷：只有 UpdateBrowseProgress（POST /article/{id}/browse/progress）会写
// browse_histories，而前端读详情不调那个接口 → 表恒空 → 浏览历史页永远空列表。
// 线上实测：App 一直在读文章详情，browse_histories 表 count = 0。
//
// 原仓库 article.service.ts:1209-1217 的 findOne 里，incrementViews 之后紧跟
// recordBrowseHistory(currentUser.id, id, undefined, {skipArticleCheck:true})，
// 包在 try/catch 里失败只记日志。我们迁移时漏了这一步。
//
// 为什么静态断言：需要真库才能验写入，go.mod 无 sqlite 驱动。
func TestFindOneRecordsBrowseHistory(t *testing.T) {
	body := funcBody(t, "article.go", "ArticleService", "FindOne")

	if !strings.Contains(body, "recordBrowse") {
		t.Error("FindOne 未调用 recordBrowse —— 浏览历史不会被记录，" +
			"历史页恒空（F-019 回归）")
	}
	// 必须判匿名：匿名访客不该建历史记录（原仓库 if (currentUser)）
	if !strings.Contains(body, "actor.Anonymous()") {
		t.Error("FindOne 记录浏览历史前未判 actor.Anonymous() —— " +
			"匿名访客会写入空 user_id 的记录")
	}
}

// TestRecordBrowseDoesNotIncrViews 断言 recordBrowse **不动 views 计数**。
//
// FindOne 已经 IncrCounter(views, 1) 过了；recordBrowse 若再加会让阅读量翻倍。
// 原仓库也是两处各管一件事：incrementViews 管文章计数，recordBrowseHistory 管用户历史。
func TestRecordBrowseDoesNotIncrViews(t *testing.T) {
	body := funcBody(t, "article.go", "ArticleService", "recordBrowse")
	if strings.Contains(body, `"views"`) {
		t.Error("recordBrowse 不应操作 views 计数 —— FindOne 已经加过，" +
			"重复加会让阅读量翻倍")
	}
}
