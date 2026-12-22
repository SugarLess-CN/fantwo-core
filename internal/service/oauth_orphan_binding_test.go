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

// F-027 回归防线：RemoveUser 删号时必须一并硬删该用户的第三方登录绑定。
//
// 2026-12-22 线上：用户删号后用同一个 QQ 重新登录，unionid 命中那条
// **指向已删用户**的旧绑定 → FindUserByID 被软删过滤 → 404 ErrUserNotExist，
// 而且每次重试都撞同一条死绑定 → 永远登不回来。
//
// 绑定表的唯一索引是 (provider, openid) 不含 deleted_at，绑定本身也不走软删；
// 所以只软删 user 行不够，绑定必须 Unscoped 硬删（否则上一条第三方身份永远被占着）。
//
// 为什么用源码静态断言而不是跑库：RemoveUser 直接走 s.d.DB（gorm），
// go.mod 无 sqlite 驱动，单测起不了库 —— 与 F-017/F-022 同一处理方式。

func userServiceFuncBody(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile("user_service.go")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "user_service.go", src, 0)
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
	t.Fatalf("找不到 UserService.%s", name)
	return ""
}

// TestRemoveUserDropsOAuthBindings 删号必须清理该用户的 user_oauth_binding（硬删）。
func TestRemoveUserDropsOAuthBindings(t *testing.T) {
	body := userServiceFuncBody(t, "RemoveUser")

	if !strings.Contains(body, "UserOAuthBinding") {
		t.Error("RemoveUser 未清理 user_oauth_binding：删号后旧绑定仍指向已删用户 → 重新登录 404")
	}
	if !strings.Contains(body, "Unscoped") {
		t.Error("删除 user_oauth_binding 必须 Unscoped 硬删（唯一索引 (provider, openid) 不含 deleted_at）")
	}
	if !strings.Contains(body, "user_id = ?") {
		t.Error("删除绑定必须按 user_id 限定，不能无差别删全表")
	}
}

// TestFindOrCreateAdoptsOnlyLiveOwner FindOrCreateByOAuth 命中绑定后必须校验 owner 存活。
func TestFindOrCreateAdoptsOnlyLiveOwner(t *testing.T) {
	body := oauthFuncBody(t, "FindOrCreateByOAuth")

	for _, want := range []string{
		"FindUserByID",      // 校验绑定指向的用户
		"HardDeleteBinding", // 孤儿绑定必须硬删（否则重建号撞 uk）
		"IsNotFound",        // 只有「查不到」才当已删，查询出错不能删绑定
	} {
		if !strings.Contains(body, want) {
			t.Errorf("FindOrCreateByOAuth 缺少 %q —— 删号后重新登录会 404", want)
		}
	}
}

// oauthFuncBody 取 oauth_service.go 中某个函数体源码文本（AST）。
func oauthFuncBody(t *testing.T, name string) string {
	t.Helper()
	src, err := os.ReadFile("oauth_service.go")
	if err != nil {
		t.Fatal(err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), "oauth_service.go", src, 0)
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
	t.Fatalf("找不到 OAuthService.%s", name)
	return ""
}
