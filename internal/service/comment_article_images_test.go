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

// TestCommentAttachImagesCoversArticle 锁死 F-020：评论的 attachImages 必须处理
// 内嵌 article.images，否则 comment.article.images 只有 origin、三档全空。
//
// 用户 2026-12-09 反馈「为什么这个评论只有一张原图，其他的图片呢」——
// 原实现的 collect/fill 只遍历 v.Images 与 v.Author.Avatar，完全没碰 v.Article。
func TestCommentAttachImagesCoversArticle(t *testing.T) {
	src, err := os.ReadFile("comment.go")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "comment.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var body string
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "attachImages" || fd.Recv == nil {
			continue
		}
		var b strings.Builder
		if err := printer.Fprint(&b, token.NewFileSet(), fd.Body); err != nil {
			t.Fatal(err)
		}
		body = b.String()
	}
	if body == "" {
		t.Fatal("找不到 CommentService.attachImages")
	}
	if !strings.Contains(body, "Article") {
		t.Error("attachImages 未处理内嵌 Article —— comment.article.images 三档会全空（F-020 回归）")
	}
	if !strings.Contains(body, "Article.Images") {
		t.Error("attachImages 未遍历 Article.Images")
	}
}
