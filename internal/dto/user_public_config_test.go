package dto

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestUserPublicConfigFields 锁死用户 2026-12-04 指定的字段清单：
// GET /user/{id} 的 config **只给 11 个字段**，佣金与通知偏好一律不返回。
//
// 清单（与用户截图红框一一对应）：
//
//	id / user_id / updated_at
//	hide_collections / hide_comments / hide_favorites / hide_followers / hide_followings / hide_tags
//	remark / watermark_enabled
func TestUserPublicConfigFields(t *testing.T) {
	want := map[string]bool{
		"id": true, "user_id": true, "updated_at": true,
		"hide_collections": true, "hide_comments": true, "hide_favorites": true,
		"hide_followers": true, "hide_followings": true, "hide_tags": true,
		"remark": true, "watermark_enabled": true,
	}
	b, err := json.Marshal(UserPublicConfigDto{ID: "c1", UserID: "u1", HideTags: true})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	for k := range m {
		if !want[k] {
			t.Errorf("多出字段 %q —— 公开配置只允许 11 个字段（佣金/通知不得泄漏）", k)
		}
	}
	for k := range want {
		if _, ok := m[k]; !ok {
			t.Errorf("缺少字段 %q", k)
		}
	}
	// 显式反向断言：任何 commission / notification 字样都不许出现
	s := string(b)
	if strings.Contains(s, "commission") {
		t.Error("公开配置泄漏佣金字段")
	}
	if strings.Contains(s, "notification") {
		t.Error("公开配置泄漏通知偏好字段")
	}
}

// TestUserPublicDtoShadowsConfig 断言 UserPublicDto 的外层 Config **遮蔽**内嵌 UserDto.Config。
//
// 为什么需要这条：UserDto.Config 是 *UserConfigDto（28 字段含佣金），被 login/profile 共用。
// /user/{id} 用 UserPublicDto 内嵌 UserDto 并以同名字段覆盖 config 键 ——
// 若遮蔽失效（比如有人把外层字段改名），响应里就会变成完整 28 字段，佣金泄漏。
func TestUserPublicDtoShadowsConfig(t *testing.T) {
	v := UserPublicDto{
		UserDto: UserDto{
			ID: "u1",
			// 故意塞一份完整配置：遮蔽生效时它不该出现在 JSON 里
			Config: &UserConfigDto{ID: "full", ArticleCommissionRate: 42},
		},
		Config: &UserPublicConfigDto{ID: "pub", HideFavorites: true},
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]interface{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	cfg, ok := m["config"].(map[string]interface{})
	if !ok {
		t.Fatalf("config 缺失或类型错: %s", b)
	}
	if cfg["id"] != "pub" {
		t.Errorf("遮蔽失效 —— config.id 应为 pub，实际 %v（说明输出的是内嵌完整配置）", cfg["id"])
	}
	if strings.Contains(string(b), "commission") {
		t.Error("遮蔽失效导致佣金字段泄漏")
	}
	if len(cfg) != 11 {
		t.Errorf("公开 config 应为 11 字段，实际 %d", len(cfg))
	}
}
