package infra

import (
	"math"
	"testing"
)

// TestWatermarkFontSizeScalesLinearly 锁死「水印按图片宽度等比」（用户 2026-12-10 指定）。
//
// 回归防线：原实现 clamp 到 [14,72]，两端都破坏比例 ——
// 200px 图被抬到 14（占比 7%），6000px 图被压到 72（占比 1.2%，几乎看不见）。
// 现在只保留 6px 保底防 0，不设上限。
func TestWatermarkFontSizeScalesLinearly(t *testing.T) {
	for _, w := range []int{200, 400, 800, 1200, 2000, 3000, 4000, 6000} {
		size := fontSizeFor(w, 0) // 直接调生产逻辑，不重算公式
		pct := float64(size) / float64(w)
		// 允许四舍五入带来的误差：±0.5px / w
		tol := 0.5 / float64(w)
		if math.Abs(pct-wmAutoFontSizeRatio) > tol+1e-9 {
			t.Errorf("%dpx: 字号 %d 占比 %.4f，偏离目标 %.4f（比例被破坏）",
				w, size, pct, wmAutoFontSizeRatio)
		}
	}
	// 保底只在极小图生效，不该影响正常尺寸
	if got := strokeRadiusFor(42); got < 1 {
		t.Errorf("42px 字的轮廓半径应 >=1，实际 %d", got)
	}
}

// TestStrokeRadiusScalesWithFont 轮廓宽度必须随字号走。
//
// 固定 2px 在大图上会细到看不见：字号 11→168 涨 15 倍而边框不变，
// 相对粗细掉 15 倍（实测 4800px 图水印几乎不可见）。
func TestStrokeRadiusScalesWithFont(t *testing.T) {
	small := strokeRadiusFor(11)
	big := strokeRadiusFor(168)
	if big <= small {
		t.Errorf("大字号的轮廓应更粗：11px→%d, 168px→%d", small, big)
	}
	// 保底：任何字号都不能算出 0（否则无轮廓）
	for _, s := range []int{1, 6, 11, 42, 168, 500} {
		if r := strokeRadiusFor(s); r < wmStrokeMin {
			t.Errorf("字号 %d 的轮廓半径 %d 低于保底 %d", s, r, wmStrokeMin)
		}
	}
}

// TestStrokeRingIsCircularNotSolid 环点数必须是 O(r) 而非 O(r²)。
//
// 性能防线：实心方块每点重绘全部文字，r=9 时 361 次 → 单张 4800px 图耗时 110 秒。
// 改圆周取样后降到 72 点，实测 24 秒。若有人改回实心方块，此断言会失败。
func TestStrokeRingIsCircularNotSolid(t *testing.T) {
	for _, r := range []int{5, 9, 12, 20} {
		n := len(strokeRing(r))
		solid := (2*r+1)*(2*r+1) - 1
		if n >= solid {
			t.Errorf("r=%d 用了 %d 点（实心方块 %d）—— 退化成 O(r²)，大图会慢到不可用", r, n, solid)
		}
		// 上界：圆周长约 2πr，取宽松上界 10r 容忍整点抖动
		if n > 10*r {
			t.Errorf("r=%d 点数 %d 超出 O(r) 预期", r, n)
		}
		if n == 0 {
			t.Errorf("r=%d 环为空，水印将没有轮廓", r)
		}
	}
}
