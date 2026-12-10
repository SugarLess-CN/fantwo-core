package service

import (
	"reflect"
	"testing"
)

func TestExtractImagesFromContent(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    []string
	}{
		{"空正文", "", nil},
		{"无 img", "<p>纯文字</p>", nil},
		{"双引号", `<p><img src="/uploads/a.jpg"></p>`, []string{"/uploads/a.jpg"}},
		{"单引号", `<img src='/uploads/b.png'>`, []string{"/uploads/b.png"}},
		{"无引号", `<img src=/uploads/c.webp>`, []string{"/uploads/c.webp"}},
		{"自闭合", `<img src="/a.jpg" />`, []string{"/a.jpg"}},
		{"大写标签", `<IMG SRC="/a.JPG">`, []string{"/a.JPG"}},
		{"属性在前", `<img class="x" width="100" src="/a.jpg" alt="y">`, []string{"/a.jpg"}},
		{"跨行属性", "<img\n  class=\"x\"\n  src=\"/a.jpg\"\n>", []string{"/a.jpg"}},
		{"多图保序", `<img src="/1.jpg"><p>x</p><img src="/2.jpg">`, []string{"/1.jpg", "/2.jpg"}},
		{"去重", `<img src="/a.jpg"><img src="/a.jpg">`, []string{"/a.jpg"}},
		{"HTML 实体", `<img src="/a.jpg?x=1&amp;y=2">`, []string{"/a.jpg?x=1&y=2"}},
		{"外链", `<img src="https://cdn.example.com/a.jpg">`, []string{"https://cdn.example.com/a.jpg"}},
		{"懒加载优先", `<img src="/placeholder.gif" data-src="/real.jpg">`, []string{"/real.jpg"}},
		{"data-original", `<img src="/x.gif" data-original="/real.png">`, []string{"/real.png"}},
		{"跳过 data URI", `<img src="data:image/gif;base64,R0lGOD">`, nil},
		{"跳过 1x1", `<img src="/static/1x1.gif">`, nil},
		{"跳过 blank", `<img src="/img/blank.png">`, nil},
		{"跳过伪协议", `<img src="javascript:alert(1)">`, nil},
		{"空 src", `<img src="">`, nil},
		{"混合噪音", `<img src="data:image/png;base64,AA"><img src="/ok.jpg"><img src="/1x1.gif">`, []string{"/ok.jpg"}},
		// 关键：两个 img 各带属性，不能把第 1 个的 src 配到第 2 个的 data-src
		{"多标签不错位", `<img src="/a.jpg"><img data-src="/b.jpg" src="/ph.gif">`, []string{"/a.jpg", "/b.jpg"}},

		// 表情包过滤（用户 2026-12-08 指定：class 名 ql-emoji）
		{"ql-emoji 精确", `<img class="ql-emoji" src="/e.png">`, nil},
		{"原仓库完整名", `<img class="ql-emoji-embed__img" src="/e.png">`, nil},
		{"多 class 含表情", `<img class="foo ql-emoji-embed__img bar" src="/e.png">`, nil},
		{"单引号 class", `<img class='ql-emoji' src='/e.png'>`, nil},
		{"无引号 class", `<img class=ql-emoji src=/e.png>`, nil},
		{"大写 CLASS", `<IMG CLASS="QL-EMOJI" SRC="/e.png">`, nil},
		{"class 在 src 后", `<img src="/e.png" class="ql-emoji">`, nil},
		{"变体前缀", `<img class="ql-emoji-custom-xyz" src="/e.png">`, nil},
		{"表情与真图混合", `<img class="ql-emoji" src="/e.png"><img src="/real.jpg">`, []string{"/real.jpg"}},
		{"表情夹在中间", `<img src="/1.jpg"><img class="ql-emoji" src="/e.png"><img src="/2.jpg">`, []string{"/1.jpg", "/2.jpg"}},
		{"全是表情", `<img class="ql-emoji" src="/a.png"><img class="ql-emoji-embed__img" src="/b.png">`, nil},
		// 边界：相似但不该误杀的 class
		{"非表情相似名", `<img class="my-ql-emoji-fake" src="/ok.jpg">`, []string{"/ok.jpg"}},
		{"emoji 无 ql 前缀", `<img class="emoji" src="/ok.jpg">`, []string{"/ok.jpg"}},
		{"普通 class", `<img class="article-image responsive" src="/ok.jpg">`, []string{"/ok.jpg"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := ExtractImagesFromContent(c.content)
			if len(c.want) == 0 {
				if len(got) != 0 {
					t.Fatalf("应为空，实际 %v", got)
				}
				return
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("want %v, got %v", c.want, got)
			}
		})
	}
}

// TestImagesOrFromContent 锁死「兜底不覆盖」语义（用户明确要求：images 没东西才放进去）。
func TestImagesOrFromContent(t *testing.T) {
	content := `<img src="/from-content.jpg">`

	// 已有 images → 原样返回，不被正文覆盖
	existing := []string{"/author-uploaded.jpg"}
	got := imagesOrFromContent(existing, content)
	if !reflect.DeepEqual(got, existing) {
		t.Errorf("已有 images 时不应覆盖：want %v, got %v", existing, got)
	}

	// images 为空 → 用正文
	got = imagesOrFromContent(nil, content)
	if !reflect.DeepEqual(got, []string{"/from-content.jpg"}) {
		t.Errorf("images 为空时应从正文提取，got %v", got)
	}

	// 两者都空 → 空
	if len(imagesOrFromContent(nil, "<p>无图</p>")) != 0 {
		t.Error("两者都空时应返回空")
	}
}

// TestContentImagesOfKeepsExternalURL 锁死外链不被本地化。
//
// 实测踩到的坑：imagesOf → normalizeUploadURL → stripToRelPath 把**任何**绝对 URL
// 都剥成相对路径再拼本站域名，于是 https://cdn.example.com/a.png 变成
// http://本站/uploads/a.png，图 404。contentImagesOf 必须分流保住外链。
func TestContentImagesOfKeepsExternalURL(t *testing.T) {
	raw := []string{
		"https://cdn.example.com/a.png",
		"/uploads/2026/12/03/aa/bb/local.jpg",
		"http://other.example.org/x.gif",
	}
	got := contentImagesOf(nil, raw)
	if len(got) != 3 {
		t.Fatalf("应 3 项，实际 %d", len(got))
	}
	if got[0].Origin != "https://cdn.example.com/a.png" {
		t.Errorf("外链被改写: %q", got[0].Origin)
	}
	if got[2].Origin != "http://other.example.org/x.gif" {
		t.Errorf("外链被改写: %q", got[2].Origin)
	}
	// 本站相对路径保持相对（无 cfg 时不拼域名），交给后续 attachImages 解析
	if got[1].Origin == "" {
		t.Error("本站图 origin 不应为空")
	}
}

// TestImagesOrContentImagesFallback 端到端：images 空 → 正文兜底且保外链。
func TestImagesOrContentImagesFallback(t *testing.T) {
	content := `<img src="https://cdn.example.com/ext.png"><img src="/uploads/local.jpg">`
	got := imagesOrContentImages(nil, nil, content)
	if len(got) != 2 {
		t.Fatalf("应提 2 张，实际 %d", len(got))
	}
	if got[0].Origin != "https://cdn.example.com/ext.png" {
		t.Errorf("正文外链被本地化: %q", got[0].Origin)
	}
	// 已有 images 时不看正文
	got2 := imagesOrContentImages(nil, []string{"/uploads/mine.jpg"}, content)
	if len(got2) != 1 {
		t.Fatalf("已有 images 时不该用正文，实际 %d 项", len(got2))
	}
}

// TestOriginPathOfThumb 锁死缩略图变体→原图候选的推导（2026-12-09）。
//
// 用户反馈「评论只有一张原图，其他图片呢」：正文插的是 xxx-small.jpg，
// uploads.path 存的是原图 xxx.jpg，精确匹配查不到 → 三档全空。
func TestOriginPathOfThumb(t *testing.T) {
	base := "2026/12/03/c0/1d/abc660"
	for _, suffix := range []string{"-small.jpg", "-medium.jpg", "-large.jpg", "-thumb.jpg", "-SMALL.JPG"} {
		got := originPathOfThumb(base + suffix)
		if len(got) == 0 {
			t.Fatalf("%s 应识别为变体", suffix)
		}
		if got[0] != base+".jpg" {
			t.Errorf("%s 首选候选应为 .jpg，实际 %s", suffix, got[0])
		}
		// 原图扩展名未知（缩略图统一 jpg），必须给 png/webp 等候选
		found := false
		for _, p := range got {
			if p == base+".png" {
				found = true
			}
		}
		if !found {
			t.Errorf("%s 候选里应含 .png（原图可能是 png）", suffix)
		}
	}
	// 非变体路径不该触发二次查询
	for _, p := range []string{base + ".jpg", base + ".png", base + "-original.jpg", base + "-x.jpg"} {
		if got := originPathOfThumb(p); got != nil {
			t.Errorf("%s 不是缩略图变体，应返回 nil，实际 %v", p, got)
		}
	}
}
