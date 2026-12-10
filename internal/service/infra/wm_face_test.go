package infra

import (
	"testing"

	"golang.org/x/image/font/sfnt"
)

// 防的 bug：换字体后某些字符没有字形 → 水印里静默缺字（© 就这样丢过一次）。
//
// 2026-12-10 起单字体（猫啃什锦黑）同时覆盖中英文，不再断言 *fallbackFace 类型，
// 改为**逐字符查 GlyphIndex** —— 比类型断言更直接，也不依赖内部实现形态。
func TestWatermarkFaceCoverage(t *testing.T) {
	face, err := newWatermarkFace(40)
	if err != nil {
		t.Fatalf("建字体面失败: %v", err)
	}
	defer face.Close()

	f, err := loadWatermarkFont()
	if err != nil {
		t.Fatalf("加载字体失败: %v", err)
	}
	buf := &sfnt.Buffer{}
	// 拉丁 + 符号 + 中文混排：全部应有字形
	text := "©仅供内部使用 PicArt 123 ®"
	var missing []rune
	for _, r := range text {
		if r == ' ' {
			continue
		}
		gi, err := f.GlyphIndex(buf, r)
		if err != nil || gi == 0 {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("缺字形 %q —— 水印会静默丢字", string(missing))
	}
}

// TestWatermarkFontIsUnified 锁死「中英文同一套字体」（用户 2026-12-10 指定
// 「拉丁字体也用猫啃什锦黑」）。
//
// 回归防线：若有人改回「拉丁主字体 + 中文回退」的双字体方案，
// 或换成不含中文/不含拉丁的字体，此断言会失败。
func TestWatermarkFontIsUnified(t *testing.T) {
	f, err := loadWatermarkFont()
	if err != nil {
		t.Fatalf("加载字体失败: %v", err)
	}
	buf := &sfnt.Buffer{}
	// 同一个 font 必须同时给出中文与拉丁字形
	for _, r := range []rune{'供', '故', '障', 'A', 'z', '0', '©', '®'} {
		gi, err := f.GlyphIndex(buf, r)
		if err != nil || gi == 0 {
			t.Errorf("单字体缺 %q 的字形（index=%d err=%v）—— 中英文必须由同一套字体覆盖", r, gi, err)
		}
	}
}
