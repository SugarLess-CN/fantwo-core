// 基础设施域：图片文字水印绘制。
//
// 对齐原仓库 tmp/picart/src/modules/upload/watermark.service.ts：
//   - 上传场景为 avatar 时不加水印（skipScenes）；
//   - 水印文字来自模板（默认 `{nickname}`），取上传者昵称；
//   - 位置 / 透明度 / 字号可配，默认右下角、0.55 透明度、字号按图片短边自适应；
//   - 文字先画一层半透明黑色投影再画主体，保证在亮/暗背景上都可读。
//
// 字体：**猫啃什锦黑 MaokenAssortedSans** 子集（OFL-1.1，见 assets/LICENSE-OFL-Maoken.txt）。
// 编译期 go:embed 进二进制；**中英文数字符号同一套字形**（2026-12-10 用户指定
// 「拉丁字体也用猫啃什锦黑」）—— 不再用 Segoe UI + 中文回退的双字体方案，
// 中英混排风格统一，且彻底摆脱微软专有字体的分发限制。
//
// 绘制：**github.com/fogleman/gg**（2D 绘图库，MIT，纯 Go）。
// 2026-12-02 用户指定「引入第三方成熟库，不要自己写」—— 原先手写
// font.Drawer + 手算坐标，做「平铺 + 旋转 + 九宫格」要自己算变换矩阵，
// 又长又容易错。gg 提供 Push/Rotate/Translate 变换栈与 DrawStringAnchored，
// 平铺与九宫格都是十几行。字体仍走 embed + opentype.Face 传给 gg（不读系统字体）。
//
// 两种形态（2026-12-02 用户指定，配置键 upload_watermark_type / _location）：
//
//	type=1 全屏平铺 —— 斜向铺满整图，防裁剪、防局部盗用
//	type=2 单点定位 —— 九宫格 1~9：左上/上中/右上/中左/中中/中右/左下/下中/右下
package infra

import (
	_ "embed"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/disintegration/imaging"
	"github.com/fogleman/gg"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"math"
)

// watermarkFontBytes 猫啃什锦黑子集（**中英文统一**，2026-12-10 用户指定）。
//
// 全量 31220 字符按目标集抽子集 → 7640 字符 / 2.59 MB，
// 拉丁字母、数字、© ® 与常用符号覆盖 96/97（仅缺 ™），中文零缺字。
// 上游 OFL 有 Reserved Font Name（"Assorted"/"什锦"），子集已改名为
// Fantwo Watermark CJK —— 重抽子集时必须同样改名，否则违反 OFL §3。
//
//go:embed assets/watermark.otf
var watermarkFontBytes []byte

// 水印默认参数（config 表可覆盖，见 model.DefaultConfigSeeds 的 upload_watermark_*）。
const (
	wmDefaultOpacity  = 0.16
	wmDefaultTemplate = "{nickname}"
	// 水印形态（与配置键 upload_watermark_type 对应）
	WmTypeTile     = 1 // 全屏平铺
	WmTypePosition = 2 // 单点定位（九宫格）

	// 平铺参数
	wmTileAngleDeg  = -30.0 // 斜向角度（负值 = 逆时针，视觉上从左下往右上）
	wmTileGapXRatio = 1.25  // 横向间距 = 文字宽 * 该系数
	wmTileGapYRatio = 1.9   // 纵向间距 = 文字高 * 该系数

	// 自适应字号：**严格按图片宽度等比**（用户 2026-12-10 指定「水印大小按比例来」）。
	//
	// # 为什么去掉上限（原仓库有 maxFontSize:72，我们不照抄）
	//
	// 原仓库 DEFAULT_WATERMARK_CONFIG 是 ratio 0.035 + clamp[14,72]。
	// 实测该 clamp 在两端都破坏比例：
	//
	//	 200px → 应 7px，被抬到 14 → 占比 7.0%（水印过大，糊住小图）
	//	6000px → 应 210px，被压到 72 → 占比 1.2%（水印几乎看不见）
	//
	// 用户要的是「不同大小的图，水印看起来一样大（相对画面）」，
	// 所以**只保留一个极小的保底**防止 0px 无法渲染，不设上限。
	//
	// 保底 6px 的依据：低于 6px 中文字形已无法辨认，画了也是噪点；
	// 而 200px 宽的图按比例本就该是 7px，保底不会误伤正常尺寸。
	wmAutoFontSizeRatio = 0.035
	wmMinFontSize       = 6 // 仅防 0/负值，不参与正常尺寸的裁剪
	wmDefaultMargin     = 16
)

// fontCache 解析后的字体（进程内单例；opentype.Font 不可变，可并发复用）。
var (
	watermarkFont     *opentype.Font // 猫啃什锦黑（中英文统一）
	watermarkFontErr  error
	watermarkFontOnce bool
)

// loadWatermarkFont 懒解析嵌入字体（失败缓存错误，避免反复重试）。
//
// 2026-12-10 起**只有一个字体**：猫啃什锦黑同时覆盖中英文与符号，
// 不再需要「拉丁主 + 中文回退」的双字体组合。
func loadWatermarkFont() (*opentype.Font, error) {
	if watermarkFontOnce {
		return watermarkFont, watermarkFontErr
	}
	watermarkFontOnce = true
	f, err := opentype.Parse(watermarkFontBytes)
	if err != nil {
		watermarkFontErr = fmt.Errorf("解析水印字体(猫啃什锦黑)失败: %w", err)
		return nil, watermarkFontErr
	}
	watermarkFont = f
	return f, nil
}

// newWatermarkFace 建字体面（猫啃什锦黑，中英文统一）。
//
// 返回值实现了 font.Face，可直接交给 gg 的 SetFontFace。
// 2026-12-10 前是「Segoe UI 主 + Noto 中文回退」的 fallbackFace 双字体组合；
// 现在单字体全覆盖，少一次 NewFace 与一层 Glyph 查找，也去掉了专有字体依赖。
func newWatermarkFace(size float64) (font.Face, error) {
	f, err := loadWatermarkFont()
	if err != nil {
		return nil, err
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size: size, DPI: 72, Hinting: font.HintingFull,
	})
	if err != nil {
		return nil, fmt.Errorf("创建水印字体面失败: %w", err)
	}
	return face, nil
}

// WatermarkOptions 单次绘制参数。
type WatermarkOptions struct {
	Text string // 最终文字（模板已替换）
	// Type 形态：WmTypeTile(1) 全屏平铺 / WmTypePosition(2) 单点定位。
	Type int
	// Location 九宫格位置 1~9（仅 Type=WmTypePosition 生效）：
	//   1 左上  2 上中  3 右上
	//   4 中左  5 中中  6 中右
	//   7 左下  8 下中  9 右下
	Location int
	Opacity  float64 // 0..1
	FontSize int     // 0 = 按图片宽度自适应
	Margin   int     // 0 = 用默认边距
}

// drawWatermark 返回叠加水印后的新图；src 不被修改。
//
// 全程用 gg（github.com/fogleman/gg）绘制：它带变换栈与锚点文字，
// 平铺与九宫格都不需要手算坐标。
func drawWatermark(src image.Image, opt WatermarkOptions) (image.Image, error) {
	text := strings.TrimSpace(opt.Text)
	if text == "" {
		return src, nil
	}
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return src, fmt.Errorf("图片尺寸非法: %dx%d", w, h)
	}

	size := fontSizeFor(w, opt.FontSize)

	// 带中文回退的字体面：Segoe UI（拉丁/符号）→ Noto Sans SC（中文）
	face, err := newWatermarkFace(float64(size))
	if err != nil {
		return src, err
	}
	defer face.Close()

	opacity := opt.Opacity
	if opacity <= 0 || opacity > 1 {
		opacity = wmDefaultOpacity
	}

	dc := gg.NewContextForImage(src)
	dc.SetFontFace(face)

	// 字形：**中空轮廓（镂空）+ 粗体**（用户 2026-12-10 指定）。
	//
	// 改前是「实心深灰字 + 白描边」，用户明确要求「应该是粗体，中空的字体」。
	//
	// # 中空怎么实现（gg 没有原生文字描边 API）
	//
	// 用**两层相减**：先在独立图层画粗描边（多方向偏移叠出边框），
	// 再把「字形本体」以 alpha=0 从该图层**挖掉**（dst-out 合成），
	// 剩下的就是只有轮廓、内部完全透明的镂空字。最后整层贴回原图。
	//
	// 为什么不能直接在原图上画：原图不透明，alpha=0 的笔画盖上去不会「擦除」，
	// 只会什么都不做 —— 必须在独立透明图层上做减法。
	//
	alpha8 := uint8(255 * opacity)
	stroke := strokeRadiusFor(size)

	// **先做单元、再平铺**（2026-12-10 性能重构）。
	//
	// 改前：每个环点都在**整张图**上重绘一遍平铺文字 → O(环点数 × 图面积 × 文字条数)。
	// 实测 400px 0.26s / 1200px 2.6s / 3000px **20.1s → 网关 524 超时**。
	//
	// 改后：在一个「单条文字 + 边距」的小画布上完成膨胀与挖空，
	// 得到一枚镂空字印章，再把它平铺/定位到大图。
	// 环点运算只作用于小 tile，**与图片尺寸无关**；大图只多一次 DrawImage 平铺。
	tile := buildHollowTile(face, text, size, stroke, alpha8)

	switch opt.Type {
	case WmTypePosition:
		drawTilePositioned(dc, tile, opt.Location, opt.Margin)
	default: // WmTypeTile —— 默认全屏平铺
		drawTileTiled(dc, tile)
	}
	return dc.Image(), nil
}

// buildHollowTile 造一枚「中空粗轮廓」文字印章（透明底）。
//
// 尺寸 = 文字宽高 + 2×(轮廓半径+1) 边距，保证膨胀不被裁切。
// 这一步的耗时只与**字号**有关，与图片大小无关 —— 这是性能关键。
func buildHollowTile(face font.Face, text string, fontSize, stroke int, alpha8 uint8) image.Image {
	probe := gg.NewContext(1, 1)
	probe.SetFontFace(face)
	tw, th := probe.MeasureString(text)
	pad := float64(stroke + 2)
	tw += pad * 2
	th += pad * 2
	if tw < 1 {
		tw = 1
	}
	if th < 1 {
		th = 1
	}
	W, H := int(math.Ceil(tw)), int(math.Ceil(th))
	ascent := float64(face.Metrics().Ascent.Ceil())
	baseline := pad + ascent

	// 膨胀层：沿圆周偏移叠印
	ring := gg.NewContext(W, H)
	ring.SetFontFace(face)
	ring.SetRGBA255(255, 255, 255, int(alpha8))
	for _, o := range strokeRing(stroke) {
		ring.DrawString(text, pad+o[0], baseline+o[1])
	}
	// 字心遮罩
	hole := gg.NewContext(W, H)
	hole.SetFontFace(face)
	hole.SetRGBA255(0, 0, 0, 255)
	hole.DrawString(text, pad, baseline)

	return subtractAlpha(ring.Image(), hole.Image())
}

// drawTileTiled 把印章斜向铺满整图：以图片中心为旋转中心，奇数行错位半格。
func drawTileTiled(dc *gg.Context, tile image.Image) {
	w, h := float64(dc.Width()), float64(dc.Height())
	tb := tile.Bounds()
	tw, th := float64(tb.Dx()), float64(tb.Dy())
	if tw <= 0 || th <= 0 {
		return
	}
	gapX := tw * wmTileGapXRatio
	gapY := th * wmTileGapYRatio
	if gapX < 1 || gapY < 1 {
		return
	}
	diag := math.Hypot(w, h)
	reach := diag/2 + math.Max(gapX, gapY)

	dc.Push()
	dc.Translate(w/2, h/2)
	dc.Rotate(gg.Radians(wmTileAngleDeg))
	for row, y := 0, -reach; y <= reach; y, row = y+gapY, row+1 {
		offset := 0.0
		if row%2 == 1 {
			offset = gapX / 2
		}
		for x := -reach - offset; x <= reach; x += gapX {
			dc.DrawImage(tile, int(x-tw/2), int(y-th/2))
		}
	}
	dc.Pop()
}

// drawTilePositioned 把印章放到九宫格位置。
func drawTilePositioned(dc *gg.Context, tile image.Image, location, margin int) {
	if location < 1 || location > 9 {
		location = 9
	}
	if margin <= 0 {
		margin = wmDefaultMargin
	}
	w, h := float64(dc.Width()), float64(dc.Height())
	tb := tile.Bounds()
	tw, th := float64(tb.Dx()), float64(tb.Dy())
	m := float64(margin)
	var x, y float64
	switch (location - 1) % 3 {
	case 0:
		x = m
	case 1:
		x = (w - tw) / 2
	default:
		x = w - tw - m
	}
	switch (location - 1) / 3 {
	case 0:
		y = m
	case 1:
		y = (h - th) / 2
	default:
		y = h - th - m
	}
	dc.DrawImage(tile, int(x), int(y))
}

// 轮廓宽度按字号等比（用户 2026-12-10 指定「水印大小按比例」）。
//
// wmStrokeRatio 相对字号的比例：0.055 意味着 42px 字 → 2px 边、168px 字 → 9px 边，
// 视觉上边框粗细与字形大小始终协调。保底 1px 防止极小图算出 0。
const (
	wmStrokeRatio = 0.055
	wmStrokeMin   = 1
)

// fontSizeFor 由图片宽度推水印字号（explicit>0 时用显式值）。
//
// **严格等比，不设上限**（用户 2026-12-10 指定「水印大小按比例来」）：
// 6000px 图 → 210px 字，与 600px 图 → 21px 字在画面上占比一致（均 3.5%）。
// 只保留 wmMinFontSize 保底防 0px 无法渲染。
//
// 抽成独立函数是为了让单测能直接调生产逻辑 —— 早先测试自己重算公式，
// 把上限加回生产代码时断言仍全绿（无效断言），必须避免。
func fontSizeFor(width, explicit int) int {
	if explicit > 0 {
		return explicit
	}
	size := int(math.Round(float64(width) * wmAutoFontSizeRatio))
	if size < wmMinFontSize {
		size = wmMinFontSize
	}
	return size
}

// strokeRadiusFor 由字号推轮廓半径（像素，整数——偏移绘制只能整像素）。
func strokeRadiusFor(fontSize int) int {
	r := int(math.Round(float64(fontSize) * wmStrokeRatio))
	if r < wmStrokeMin {
		r = wmStrokeMin
	}
	return r
}

// strokeRing 生成半径 r 的方形环偏移点（不含中心）。
//
// 只取**环上**的点而非整个实心方块：内部会被后续挖空，
// 画了也是浪费（r=2 时实心 25 点 vs 环上 16 点）。
func strokeRing(r int) [][2]float64 {
	if r <= 0 {
		return nil
	}
	// **只取圆周上的点**，不是整个实心方块。
	//
	// 为什么：实心方块是 O(r²) 个点，每点都要重绘一遍全部文字 ——
	// 大图 r=9 时 361 次 × 平铺上百条文字，实测单张耗时 110 秒（不可接受）。
	// 圆周是 O(r) 个点（r=9 时约 56 个），视觉效果等价：
	// 字形本身是实心的，沿圆周偏移一圈即可得到均匀的外扩轮廓，
	// 内部点画了也会被字形自己覆盖，纯属浪费。
	//
	// 用中点圆算法的判据 |dx²+dy²-r²| <= r 取「贴近圆周」的整点，
	// 保证 8 邻域连续无缺口（斜角不断线）。
	out := make([][2]float64, 0, 8*r)
	seen := make(map[[2]int]struct{}, 8*r)
	add := func(dx, dy int) {
		if dx == 0 && dy == 0 {
			return
		}
		k := [2]int{dx, dy}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		out = append(out, [2]float64{float64(dx), float64(dy)})
	}
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			d2 := dx*dx + dy*dy
			// 落在 [r-0.5, r+0.5] 环带内的整点
			lo := (2*r - 1) * (2*r - 1) / 4
			hi := (2*r + 1) * (2*r + 1) / 4
			if d2 >= lo && d2 <= hi {
				add(dx, dy)
			}
		}
	}
	// 小半径时环带可能漏点（r=1 只有 4 个正交点，缺斜角）→ 补 8 邻域
	if r <= 2 {
		for dy := -r; dy <= r; dy++ {
			for dx := -r; dx <= r; dx++ {
				add(dx, dy)
			}
		}
	}
	return out
}

// subtractAlpha 从 dst 中减去 mask 的不透明区域（Porter-Duff dst-out）。
//
// 结果 = dst 的颜色，alpha 乘以 (1 - mask.alpha)。
// mask 完全不透明处 → 结果全透明（挖空）；mask 透明处 → dst 原样保留。
func subtractAlpha(dst, mask image.Image) image.Image {
	b := dst.Bounds()
	out := image.NewNRGBA(b)
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dr, dg, db, da := dst.At(x, y).RGBA()
			if da == 0 {
				continue
			}
			_, _, _, ma := mask.At(x, y).RGBA()
			if ma == 0 {
				out.Set(x, y, color.NRGBA{R: uint8(dr >> 8), G: uint8(dg >> 8), B: uint8(db >> 8), A: uint8(da >> 8)})
				continue
			}
			// 剩余 alpha = da * (1 - ma/65535)
			na := uint32(da) * (65535 - uint32(ma)) / 65535
			if na == 0 {
				continue
			}
			out.Set(x, y, color.NRGBA{R: uint8(dr >> 8), G: uint8(dg >> 8), B: uint8(db >> 8), A: uint8(na >> 8)})
		}
	}
	return out
}

// gridAnchor 九宫格 1~9 → 锚点比例 (ax, ay)。
//
//	1 左上(0,0)   2 上中(0.5,0)   3 右上(1,0)
//	4 中左(0,0.5) 5 中中(0.5,0.5) 6 中右(1,0.5)
//	7 左下(0,1)   8 下中(0.5,1)   9 右下(1,1)
//
// 越界值收敛到 9（右下）—— 与原默认位置一致。
func gridAnchor(location int) (ax, ay float64) {
	if location < 1 || location > 9 {
		location = 9
	}
	col := float64((location - 1) % 3) // 0 / 1 / 2
	row := float64((location - 1) / 3) // 0 / 1 / 2
	return col * 0.5, row * 0.5
}

// clampFloat 把 v 收敛到 [lo, hi]。
func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// watermarkOptions 根据 config 与上传记录决定是否加水印、加什么字。
//
// 返回 (参数, 是否需要水印)。任一条件不满足即跳过：
//   - 场景为 avatar（原 skipScenes）
//   - 全局开关关闭
//   - 模板替换后为空
//
// watermarkOptions 兼容旧调用：不带请求级覆盖，等价于 ov=nil。
func (f *Infra) watermarkOptions(up *model.Upload) (WatermarkOptions, bool) {
	return f.watermarkOptionsWith(up, nil)
}

// watermarkOptionsWith 在后台默认值之上应用**单次上传的覆盖**（T-53）。
//
// 合并规则（三个优先级，从高到低）：
//
//	① 场景硬约束：scene=avatar 一律不打，任何覆盖都救不回来
//	   （头像打水印会把人脸盖住；这是产品约束不是配置）
//	② 请求级覆盖：客户端显式传了的字段生效
//	③ 后台默认：客户端没传的字段沿用
//	④ 全局总开关：后台把 upload_watermark_enabled 关掉 → 整站停打，
//	   客户端传 enabled=true 也不能强行开（否则全局关闭形同虚设）
//
// ov 为 nil 或字段为 nil = 「客户端没说」，沿用默认。
func (f *Infra) watermarkOptionsWith(up *model.Upload, ov *WatermarkOverride) (WatermarkOptions, bool) {
	if up == nil {
		return WatermarkOptions{}, false
	}
	// ① 场景硬约束，先于一切
	if up.Scene == SceneAvatar {
		return WatermarkOptions{}, false
	}
	enabled := f.cfg.Upload.WatermarkEnabled
	wmType := WmTypePosition
	location := 9 // 默认右下
	opacity := wmDefaultOpacity
	template := wmDefaultTemplate
	fontSize := 0
	if f.cfgSvc != nil {
		enabled = f.cfgSvc.GetBool("upload_watermark_enabled", enabled)
		template = f.cfgSvc.GetString("upload_watermark_text_template", template)
		if v := f.cfgSvc.GetInt("upload_watermark_opacity_percent", 0); v > 0 {
			opacity = float64(v) / 100
		}
		fontSize = f.cfgSvc.GetInt("upload_watermark_font_size", 0)
		// 形态与九宫格位置（2026-12-02 新增）。未配置时回退旧的 position 字符串，
		// 保证老库升级后行为不变（bottom-right = 9 右下 等）。
		if v := f.cfgSvc.GetInt("upload_watermark_type", 0); v == WmTypeTile || v == WmTypePosition {
			wmType = v
		}
		if v := f.cfgSvc.GetInt("upload_watermark_location", 0); v >= 1 && v <= 9 {
			location = v
		} else if old := f.cfgSvc.GetString("upload_watermark_position", ""); old != "" {
			location = legacyPositionToLocation(old)
		}
	}
	// ④ 全局总开关：后台关闭即整站停打，覆盖无法强行打开
	if !enabled {
		return WatermarkOptions{}, false
	}

	userID := ""
	if up.UserID != nil {
		userID = *up.UserID
	}

	// ② 请求级覆盖
	if ov != nil {
		// enabled 是「本次要不要打」，只能把默认的「打」关掉，不能反过来
		if ov.Enabled != nil && !*ov.Enabled {
			return WatermarkOptions{}, false
		}
		if ov.Type != nil {
			wmType = *ov.Type
		}
		if ov.Location != nil {
			location = *ov.Location
		}
		if ov.Opacity != nil {
			opacity = *ov.Opacity
		}
		if ov.FontSize != nil {
			fontSize = *ov.FontSize
		}
	}

	// 文字：客户端给了**原文**就用原文（仍支持占位符，但不做「无占位符则回退昵称」——
	// 那条回退是给后台模板设计的；对显式传入的文字做回退会把用户填的内容悄悄换掉）。
	// 给了空串 = 明确不要文字 → 不打水印（与后台模板替换为空同义）。
	var text string
	if ov != nil && ov.Text != nil {
		text = strings.TrimSpace(f.expandWatermarkPlaceholders(*ov.Text, userID))
	} else {
		text = f.resolveWatermarkText(template, userID)
	}
	if text == "" {
		return WatermarkOptions{}, false
	}

	// type=1（全屏）时 location 无意义，归一成 9，避免签名里出现无差别的噪声
	if wmType == WmTypeTile {
		location = 9
	}
	return WatermarkOptions{
		Text:     text,
		Type:     wmType,
		Location: location,
		Opacity:  opacity,
		FontSize: fontSize,
	}, true
}

// expandWatermarkPlaceholders 只替换占位符，**不做任何回退**。
//
// 与 resolveWatermarkText 的区别：后者在「模板无占位符 / 替换后为空」时会回退成昵称，
// 那是为后台默认模板设计的兜底。请求级文字是用户显式填的内容，回退会悄悄改掉它。
func (f *Infra) expandWatermarkPlaceholders(text, userID string) string {
	nickname, username := f.lookupUserName(userID)
	site := "PicArt"
	if f.cfgSvc != nil {
		site = f.cfgSvc.GetString("site_name", site)
	}
	text = strings.ReplaceAll(text, "{nickname}", nickname)
	text = strings.ReplaceAll(text, "{username}", username)
	return strings.ReplaceAll(text, "{site}", site)
}

// legacyPositionToLocation 旧 position 字符串 → 九宫格编号（仅在 location 未配置时兜底）。
//
// 保留它是因为老库里存的是字符串位置；升级后不读它会让水印突然跳到默认位置。
// 新配置请用 upload_watermark_type / upload_watermark_location。
func legacyPositionToLocation(pos string) int {
	switch strings.ToLower(strings.TrimSpace(pos)) {
	case "top-left":
		return 1
	case "top-center":
		return 2
	case "top-right":
		return 3
	case "center-left":
		return 4
	case "center":
		return 5
	case "center-right":
		return 6
	case "bottom-left":
		return 7
	case "bottom-center":
		return 8
	case "bottom-right":
		return 9
	default:
		return 9
	}
}

// resolveWatermarkText 用上传者昵称替换模板占位符。
//
// 占位符：{nickname}（上传者昵称）、{username}（用户名）、{site}（站点名）。
// 昵称缺失时依次回退 username → 站点名 → 空（空则不加水印）。
func (f *Infra) resolveWatermarkText(template, userID string) string {
	nickname, username := f.lookupUserName(userID)
	site := "PicArt"
	if f.cfgSvc != nil {
		site = f.cfgSvc.GetString("site_name", site)
	}
	text := template
	text = strings.ReplaceAll(text, "{nickname}", nickname)
	text = strings.ReplaceAll(text, "{username}", username)
	text = strings.ReplaceAll(text, "{site}", site)
	text = strings.TrimSpace(text)
	if text == "" || text == template {
		// 模板没有占位符或替换后为空：按回退链给默认值
		switch {
		case strings.TrimSpace(nickname) != "":
			text = nickname
		case strings.TrimSpace(username) != "":
			text = username
		default:
			text = strings.TrimSpace(site)
		}
	}
	return text
}

// lookupUserName 查上传者的昵称与用户名（查不到返回空串）。
func (f *Infra) lookupUserName(userID string) (nickname, username string) {
	if f.db == nil || strings.TrimSpace(userID) == "" {
		return "", ""
	}
	var row struct {
		Nickname *string
		Username string
	}
	// 用户表名由 auth-user 域定义（TableName() = "user"，user 是 PG 保留字）
	if err := f.db.Table(model.User{}.TableName()).
		Select("nickname, username").
		Where("id = ?", userID).
		Scan(&row).Error; err != nil {
		return "", ""
	}
	if row.Nickname != nil {
		nickname = *row.Nickname
	}
	return nickname, row.Username
}

// applyWatermarkToFile 对本地文件原地加水印：先备份无水印原图，再覆盖写入。
//
// 备份文件名 `<base>.original<ext>`；返回备份路径（供 original 元数据引用）。
// 解码失败（heic/avif 无解码器）时原样返回，不视为错误。
func (f *Infra) applyWatermarkToFile(path string, opt WatermarkOptions) (backupPath string, err error) {
	src, err := imaging.Open(path, imaging.AutoOrientation(true))
	if err != nil {
		return "", err
	}
	marked, err := drawWatermark(src, opt)
	if err != nil {
		return "", err
	}

	// 备份原图（仅首次；重复处理时不覆盖已有备份）
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	backupPath = base + ".original" + ext
	if _, statErr := os.Stat(backupPath); os.IsNotExist(statErr) {
		if copyErr := copyFile(path, backupPath); copyErr != nil {
			return "", fmt.Errorf("备份原图失败: %w", copyErr)
		}
	}

	// 覆盖主文件为带水印版本（按原格式编码，保持 mime 不变）
	if err := imaging.Save(marked, path); err != nil {
		return backupPath, fmt.Errorf("写入水印图失败: %w", err)
	}
	return backupPath, nil
}

// copyFile 复制文件（备份原图用）。
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := out.ReadFrom(in); err != nil {
		return err
	}
	return out.Sync()
}

// minInt / maxInt / clampInt 小工具（避免引入泛型与额外依赖）。
func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
