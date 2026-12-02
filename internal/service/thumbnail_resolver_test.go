package service

import (
	"testing"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
)

// 防的 bug（2026-12-02 缩略图接入）：
//  1. jsonb 字面量 "null" 被当正常 JSON 解析 → 报错或产出脏数据；
//  2. 未知档位名（配置加过新档）让整个解析失败 → 该图缩略图全丢；
//  3. 缩略图 URL 没拼 upload_url → 前端拿到相对路径（全站已统一为绝对地址）。
func TestParseThumbnailsJSON(t *testing.T) {
	withCfg := stubConfig{model.ConfigKeyUploadURL: "https://cdn.test"}

	cases := []struct {
		name       string
		raw        string
		cfg        ConfigReader
		wantLarge  string
		wantSmall  string
		wantThumb  string
		wantMedium string
	}{
		{
			name: "四档齐全 + 拼绝对地址",
			raw: `[{"name":"thumb","url":"/uploads/a-thumb.jpg"},
			       {"name":"small","url":"/uploads/a-small.jpg"},
			       {"name":"medium","url":"/uploads/a-medium.jpg"},
			       {"name":"large","url":"https://old.host/uploads/a-large.jpg"}]`,
			cfg:        withCfg,
			wantThumb:  "https://cdn.test/uploads/a-thumb.jpg",
			wantSmall:  "https://cdn.test/uploads/a-small.jpg",
			wantMedium: "https://cdn.test/uploads/a-medium.jpg",
			wantLarge:  "https://cdn.test/uploads/a-large.jpg", // 旧域名被 upload_url 覆盖
		},
		{
			name: "jsonb 字面量 null → 全空",
			raw:  "null",
			cfg:  withCfg,
		},
		{
			name: "空串 → 全空",
			raw:  "",
			cfg:  withCfg,
		},
		{
			name: "空数组 → 全空",
			raw:  "[]",
			cfg:  withCfg,
		},
		{
			name: "非法 JSON → 全空不 panic",
			raw:  "{not json",
			cfg:  withCfg,
		},
		{
			name:      "部分档位缺失 → 只填有的",
			raw:       `[{"name":"small","url":"/uploads/b-small.jpg"}]`,
			cfg:       withCfg,
			wantSmall: "https://cdn.test/uploads/b-small.jpg",
		},
		{
			name: "未知档位名被忽略，不影响已知档位",
			raw: `[{"name":"tiny","url":"/uploads/c-tiny.jpg"},
			       {"name":"large","url":"/uploads/c-large.jpg"}]`,
			cfg:       withCfg,
			wantLarge: "https://cdn.test/uploads/c-large.jpg",
		},
		{
			name:      "cfg 为 nil → 走进程级兜底（测试环境无兜底 → 相对路径）",
			raw:       `[{"name":"large","url":"/uploads/d-large.jpg"}]`,
			cfg:       nil,
			wantLarge: "/uploads/d-large.jpg",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := parseThumbnailsJSON(c.raw, c.cfg)
			if got.Thumb != c.wantThumb || got.Small != c.wantSmall ||
				got.Medium != c.wantMedium || got.Large != c.wantLarge {
				t.Fatalf("got %+v, want thumb=%q small=%q medium=%q large=%q",
					got, c.wantThumb, c.wantSmall, c.wantMedium, c.wantLarge)
			}
		})
	}
}

// IsEmpty 是调用方判「无缩略图」的唯一口径：四档全空才算空。
func TestThumbnailsDtoIsEmpty(t *testing.T) {
	if !(dto.ThumbnailsDto{}).IsEmpty() {
		t.Fatal("零值应判为空")
	}
	if (dto.ThumbnailsDto{Large: "x"}).IsEmpty() {
		t.Fatal("只有 large 也不应为空")
	}
	if (dto.ThumbnailsDto{Thumb: ""}).IsEmpty() != true {
		t.Fatal("全空串应为空")
	}
}

// Batch/ThumbnailsFor 的降级安全：db 为 nil 时必须返回空 map 而不是 panic。
// （降级启动、无数据库的单元测试路径都会走到这里。）
func TestThumbnailResolverNilDBSafe(t *testing.T) {
	r := NewThumbnailResolver(nil, nil)
	if got := r.Batch(nil, []string{"/uploads/a.jpg"}); len(got) != 0 {
		t.Fatalf("db=nil 应返回空 map，实际 %v", got)
	}
	if got := r.ThumbnailsFor(nil, "/uploads/a.jpg"); !got.IsEmpty() {
		t.Fatalf("db=nil 应返回零值，实际 %+v", got)
	}
	if got := r.ThumbnailsForMany(nil, []string{"/uploads/a.jpg", "/uploads/b.jpg"}); len(got) != 2 {
		t.Fatalf("应返回与入参等长的切片，实际 %d", len(got))
	}
}

// ThumbnailsForMany 必须与入参等长（前端按下标对齐 images[i] ↔ thumbnails[i]）。
func TestThumbnailsForManySameLength(t *testing.T) {
	r := NewThumbnailResolver(nil, nil)
	urls := []string{"", "/uploads/a.jpg", "/uploads/b.jpg"}
	got := r.ThumbnailsForMany(nil, urls)
	if len(got) != len(urls) {
		t.Fatalf("长度必须与入参一致：got %d want %d", len(got), len(urls))
	}
	// 空 url 也要占位（保持对齐），且为零值
	if !got[0].IsEmpty() {
		t.Fatalf("空 url 对应位置应为零值，实际 %+v", got[0])
	}
	if got == nil {
		t.Fatal("不能返回 nil（docs/21：数组空时 [] 不是 null）")
	}
}

// 入参归一化：绝对地址 / 带 api/v1 前缀 / 正反斜杠 都应归一成同一 key。
// 这条锁住「URL → uploads.path」的匹配口径，任何一边改了都会红。
func TestThumbnailResolverURLCanonicalization(t *testing.T) {
	same := []string{
		"https://testend.cerylab.com/uploads/2026/11/19/ab/hash.png",
		"http://testend.cerylab.com/api/v1/uploads/2026/11/19/ab/hash.png",
		"/api/v1/uploads/2026/11/19/ab/hash.png",
		"/uploads/2026/11/19/ab/hash.png",
	}
	want := "2026/11/19/ab/hash.png"
	for _, u := range same {
		if got := stripToRelPath(u); got != want {
			t.Errorf("stripToRelPath(%q) = %q, want %q", u, got, want)
		}
	}
}
