package infra

import (
	"image"
	"sort"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// fallbackFace 多字体回退面：按顺序尝试，第一个有该字形的 face 胜出。
//
// 为什么需要：水印主字体是 **Segoe UI**（用户 2026-12-02 指定），
// 它只覆盖拉丁字母与符号（3995 字符），**不含任何中文字形** ——
// 而水印文案可能是「©仅供内部使用」这样的中文。
// 直接只设 Segoe 会让中文变成 .notdef 方块/空白。
//
// 回退链：Segoe UI（拉丁/符号） → Noto Sans SC（中文）。
// font.Face 接口以 rune 为单位取字形，所以「按 rune 分发」是唯一正确的做法；
// 不能按字节或按 glyph index 分（两个字体的 index 空间互不相关）。
type fallbackFace struct {
	faces []font.Face
}

// Close 关闭全部底层 face。
//
// 注意：底层 opentype.Face 由本结构独占持有，调用方 Close 一次即可。
func (f *fallbackFace) Close() error {
	var firstErr error
	for _, x := range f.faces {
		if x == nil {
			continue
		}
		if err := x.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Glyph 按 rune 依次尝试各 face，返回第一个 ok 的结果。
//
// ok=false 表示所有字体都没有该字形（此时 font.Drawer 会跳过该字符）。
func (f *fallbackFace) Glyph(dot fixed.Point26_6, r rune) (
	dr image.Rectangle, mask image.Image, maskp image.Point, advance fixed.Int26_6, ok bool,
) {
	for _, fc := range f.faces {
		if fc == nil {
			continue
		}
		dr, mask, maskp, advance, ok = fc.Glyph(dot, r)
		if ok {
			return dr, mask, maskp, advance, true
		}
	}
	return dr, mask, maskp, advance, false
}

// GlyphBounds 字形边界，口径与 Glyph 一致（第一个能提供的 face）。
func (f *fallbackFace) GlyphBounds(r rune) (bounds fixed.Rectangle26_6, advance fixed.Int26_6, ok bool) {
	for _, fc := range f.faces {
		if fc == nil {
			continue
		}
		bounds, advance, ok = fc.GlyphBounds(r)
		if ok {
			return bounds, advance, true
		}
	}
	return bounds, advance, false
}

// GlyphAdvance 字形步进。缺失字形返回 0,false —— 让调用方知道这个字符画不出来。
func (f *fallbackFace) GlyphAdvance(r rune) (advance fixed.Int26_6, ok bool) {
	for _, fc := range f.faces {
		if fc == nil {
			continue
		}
		advance, ok = fc.GlyphAdvance(r)
		if ok {
			return advance, true
		}
	}
	return 0, false
}

// Kern 字距调整。取第一个 face 的结果（两个字体的 kerning 表无法跨字体合并，
// 而混排时的字距本就只能近似；水印是装饰性文字，这点误差不可见）。
func (f *fallbackFace) Kern(r0, r1 rune) fixed.Int26_6 {
	for _, fc := range f.faces {
		if fc == nil {
			continue
		}
		if v := fc.Kern(r0, r1); v != 0 {
			return v
		}
	}
	return 0
}

// Metrics 字体度量。取第一个 face（主字体）的度量 ——
//
// 行高/基线必须按主字体算：混排时若按中文字体算，拉丁文字会整体偏低或偏高。
// 这也是 Segoe UI 作为主字体的另一层含义（它决定整行的垂直节奏）。
func (f *fallbackFace) Metrics() font.Metrics {
	for _, fc := range f.faces {
		if fc == nil {
			continue
		}
		return fc.Metrics()
	}
	return font.Metrics{}
}

// GlyphCoverage 统计给定文本里有多少 rune 能在任一 face 中找到字形。
//
// 只给日志与测试用（生产路径不调），用于「字体缺字」这类问题的快速定位 ——
// 之前 © 渲染不出来的根因就是没有任何地方检查过覆盖率。
func (f *fallbackFace) GlyphCoverage(text string) (covered, total int, missing []rune) {
	if f == nil {
		return 0, 0, nil
	}
	for _, r := range text {
		total++
		found := false
		for _, fc := range f.faces {
			if fc == nil {
				continue
			}
			if _, ok := fc.GlyphAdvance(r); ok {
				found = true
				break
			}
		}
		if found {
			covered++
		} else {
			missing = append(missing, r)
		}
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i] < missing[j] })
	return covered, total, missing
}
