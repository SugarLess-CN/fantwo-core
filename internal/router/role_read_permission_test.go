package router

// 角色读取权限细分（2026-12-22）：
// 原 role:read 语义含糊 —— 管理端当它「读全部角色」，普通用户又需要「读自己的角色」。
// 拆成两个：
//   - role:oneread  普通用户默认拥有 —— 只能读「自己所属角色」的详情/菜单
//   - role:anyread  管理员额外赋予 —— 读任意角色、以及角色列表
//
// 这些断言守住路由层接线，防止有人把列表类又挂回 oneread（越权读全部）
// 或把详情类只挂 anyread（普通用户读自己角色 403）。

import (
	"os"
	"strings"
	"testing"
)

func readUserRoutes(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("user_routes.go")
	if err != nil {
		t.Fatalf("读取 user_routes.go 失败: %v", err)
	}
	return string(b)
}

// TestRoleReadPermissionsSplit 路由层必须用 role:oneread / role:anyread 两个权限点，
// 不再引用旧的 role:read。
func TestRoleReadPermissionsSplit(t *testing.T) {
	src := readUserRoutes(t)

	if strings.Contains(src, `"role:read"`) {
		t.Error("路由里仍引用旧的 role:read —— 该权限点已拆分删除，别再引用")
	}
	if !strings.Contains(src, `"role:oneread"`) {
		t.Error("路由缺少 role:oneread（普通用户读自己角色的权限点）")
	}
	if !strings.Contains(src, `"role:anyread"`) {
		t.Error("路由缺少 role:anyread（管理员读任意角色的权限点）")
	}
}

// TestRoleListRequiresAnyRead 列表类（GET /role、/role/list、/role/active 及 /admin/roles 别名）
// 必须只认 role:anyread —— 不能给 oneread 放行（那等于把全部角色暴露给普通用户）。
func TestRoleListRequiresAnyRead(t *testing.T) {
	src := readUserRoutes(t)
	for _, want := range []string{
		`role.GET("", canRoleAnyRead`,
		`role.GET("/list", canRoleAnyRead`,
		`role.GET("/active", canRoleAnyRead`,
		`adminRole.GET("", canRoleAnyRead`,
		`adminRole.GET("/list", canRoleAnyRead`,
		`adminRole.GET("/active", canRoleAnyRead`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("列表端点权限不对：应含 %q（只认 role:anyread）", want)
		}
	}
}

// TestRoleDetailUsesOneRead 单个角色详情/菜单走 canRoleOneRead（oneread 或 anyread 都放行），
// 归属由 handler 的 roleReadAllowed 判定。
func TestRoleDetailUsesOneRead(t *testing.T) {
	src := readUserRoutes(t)
	for _, want := range []string{
		`role.GET("/:id", canRoleOneRead`,
		`role.GET("/:id/menus", canRoleOneRead`,
		`adminRole.GET("/:id", canRoleOneRead`,
		`adminRole.GET("/:id/menus", canRoleOneRead`,
	} {
		if !strings.Contains(src, want) {
			t.Errorf("详情端点权限不对：应含 %q（oneread 或 anyread，归属由 handler 校验）", want)
		}
	}
}

// TestRoleOneReadDefinitionIncludesBoth 定义 canRoleOneRead 时必须同时接受 oneread 与 anyread。
func TestRoleOneReadDefinitionIncludesBoth(t *testing.T) {
	src := readUserRoutes(t)
	if !strings.Contains(src, `RequireAnyPermission("role:oneread", "role:anyread")`) {
		t.Error("canRoleOneRead 应接受 role:oneread 或 role:anyread 两者")
	}
	if !strings.Contains(src, `RequireAnyPermission("role:anyread")`) {
		t.Error("canRoleAnyRead 应只接受 role:anyread")
	}
}
