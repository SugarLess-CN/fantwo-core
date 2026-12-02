package infra

import (
	"testing"

	"golang.org/x/image/font/sfnt"
)

// 防的 bug：换主字体后某些字符没有字形 → 水印里静默缺字（© 就这样丢过一次）。
func TestWatermarkFaceCoverage(t *testing.T) {
	face, err := newWatermarkFace(40)
	if err != nil {
		t.Fatalf("建字体面失败: %v", err)
	}
	defer face.Close()
	ff, ok := face.(*fallbackFace)
	if !ok {
		t.Fatalf("期望 *fallbackFace，实际 %T", face)
	}
	// 拉丁 + 符号 + 中文混排：全部应有字形
	text := "©仅供内部使用 PicArt 123 ®™"
	covered, total, missing := ff.GlyphCoverage(text)
	if covered != total {
		t.Fatalf("缺字形 %q（%d/%d 覆盖）", string(missing), covered, total)
	}
}

// 主字体必须是 Segoe UI（用户指定），中文来自回退字体。
func TestWatermarkFontIsSegoeFirst(t *testing.T) {
	latin, cjk, err := loadWatermarkFonts()
	if err != nil {
		t.Fatalf("加载字体失败: %v", err)
	}
	// opentype.Font.GlyphIndex(buf, r) 返回 (index, error)
	buf := &sfnt.Buffer{}
	// © 只在拉丁主字体里
	if gi, err := latin.GlyphIndex(buf, '©'); err != nil || gi == 0 {
		t.Errorf("Segoe UI 子集缺 © 字形（index=%d err=%v）", gi, err)
	}
	// 中文只应在回退字体里
	if gi, err := cjk.GlyphIndex(buf, '供'); err != nil || gi == 0 {
		t.Errorf("Noto Sans SC 缺中文字形（index=%d err=%v）", gi, err)
	}
	if gi, _ := latin.GlyphIndex(buf, '供'); gi != 0 {
		t.Log("提示：Segoe UI 子集含中文（不应发生）")
	}
}
