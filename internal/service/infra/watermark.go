// 基础设施域：图片文字水印绘制。
//
// 对齐原仓库 tmp/picart/src/modules/upload/watermark.service.ts：
//   - 上传场景为 avatar 时不加水印（skipScenes）；
//   - 水印文字来自模板（默认 `{nickname}`），取上传者昵称；
//   - 位置 / 透明度 / 字号可配，默认右下角、0.55 透明度、字号按图片短边自适应；
//   - 文字先画一层半透明黑色投影再画主体，保证在亮/暗背景上都可读。
//
// 字体：Noto Sans SC 子集（见 assets/LICENSE-NotoSansSC.md，OFL-1.1），
// 编译期 go:embed 进二进制；覆盖 ASCII + 中文标点 + GB2312 全部 6763 汉字。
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

//go:embed assets/watermark.otf
var watermarkFontBytes []byte // Noto Sans SC（中文回退）

// watermarkLatinFontBytes **Segoe UI** 子集（2026-12-02 用户指定主字体）。
//
// 只含拉丁字母、数字与符号（495 字符 / 46 KB），**不含中文** ——
// 中文字形由上面的 Noto 回退，见 fallbackFace。
// 来源：本机 C:/Windows/Fonts/segoeui.ttf 子集化。许可见 assets/LICENSE-SegoeUI.md。
//
//go:embed assets/watermark-latin.otf
var watermarkLatinFontBytes []byte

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

	// 自适应字号：**按图片宽度**取比例，clamp 到 [min, max]。
	//
	// 对齐原仓库 watermark.service.ts 的 DEFAULT_WATERMARK_CONFIG：
	//   fontSizeRatio: 0.035 / minFontSize: 14 / maxFontSize: 72 / margin: 16
	//
	// 此前的实现是「短边 / 30 + min16/max96 + margin=字号/2」，
	// 在常见的 3:2 图上算出来比原仓库**小约 38%**（1200×800：26px vs 42px），
	// 视觉上水印过小、几乎不可读。且按短边算会让竖图的字比横图还小 ——
	// 水印的可读性应该跟图片的**宽度**走（文字是横向排布的）。
	wmAutoFontSizeRatio = 0.035
	wmMinFontSize       = 14
	wmMaxFontSize       = 72
	wmDefaultMargin     = 16 // 固定像素边距（原仓库同值），不再随字号浮动
)

// fontCache 解析后的字体（进程内单例；opentype.Font 不可变，可并发复用）。
var (
	watermarkLatinFont *opentype.Font // Segoe UI（主）
	watermarkCJKFont   *opentype.Font // Noto Sans SC（中文回退）
	watermarkFontErr   error
	watermarkFontOnce  bool
)

// loadWatermarkFonts 懒解析两个嵌入字体（失败缓存错误，避免反复重试）。
//
// 返回 (拉丁主字体, 中文回退字体)。两者任一解析失败都视为失败 ——
// 缺拉丁会画不出 © 与字母，缺中文会让中文水印变成方块。
func loadWatermarkFonts() (*opentype.Font, *opentype.Font, error) {
	if watermarkFontOnce {
		return watermarkLatinFont, watermarkCJKFont, watermarkFontErr
	}
	watermarkFontOnce = true
	latin, err := opentype.Parse(watermarkLatinFontBytes)
	if err != nil {
		watermarkFontErr = fmt.Errorf("解析水印主字体(Segoe UI)失败: %w", err)
		return nil, nil, watermarkFontErr
	}
	cjk, err := opentype.Parse(watermarkFontBytes)
	if err != nil {
		watermarkFontErr = fmt.Errorf("解析水印回退字体(Noto Sans SC)失败: %w", err)
		return nil, nil, watermarkFontErr
	}
	watermarkLatinFont, watermarkCJKFont = latin, cjk
	return latin, cjk, nil
}

// newWatermarkFace 建**带中文回退**的字体面（Segoe UI 优先，Noto 兜底）。
//
// 返回值实现了 font.Face，可直接交给 gg 的 SetFontFace 或 font.Drawer。
func newWatermarkFace(size float64) (font.Face, error) {
	latin, cjk, err := loadWatermarkFonts()
	if err != nil {
		return nil, err
	}
	opts := &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull}
	lf, err := opentype.NewFace(latin, opts)
	if err != nil {
		return nil, fmt.Errorf("创建主字体面失败: %w", err)
	}
	cf, err := opentype.NewFace(cjk, opts)
	if err != nil {
		_ = lf.Close()
		return nil, fmt.Errorf("创建回退字体面失败: %w", err)
	}
	return &fallbackFace{faces: []font.Face{lf, cf}}, nil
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

	size := opt.FontSize
	if size <= 0 {
		// 按宽度取比例（对齐原仓库 resolveFontSize：imageWidth * fontSizeRatio）
		size = int(math.Round(float64(w) * wmAutoFontSizeRatio))
	}
	size = clampInt(size, wmMinFontSize, wmMaxFontSize)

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

	// 配色：**白色描边 + 深色主体**。
	//
	// 为什么不是「白色主体 + 黑色投影」：用户提供的参考图里水印是深色字，
	// 而社区素材大量是浅色背景 —— 白字在浅底上几乎不可见（只有投影像空心轮廓）。
	// 白描边 + 深主体的组合在浅底是「黑字白边」（清晰），
	// 在深底是「深字 + 白边轮廓」（仍可辨），两头都成立，这是字幕常用的做法。
	// ascent 用于单点定位手算基线（见 drawPositionedText 注释）
	ascent := float64(face.Metrics().Ascent.Ceil())

	stroke := color.RGBA{R: 255, G: 255, B: 255, A: uint8(255 * opacity * 0.85)}
	main := color.RGBA{R: 40, G: 40, B: 40, A: uint8(255 * opacity)}

	// 描边：8 方向各偏移 1px 画一遍（gg 没有原生文字描边）
	strokeOffsets := [][2]float64{
		{-1, -1}, {0, -1}, {1, -1},
		{-1, 0}, {1, 0},
		{-1, 1}, {0, 1}, {1, 1},
	}
	for _, o := range strokeOffsets {
		dc.SetRGBA255(int(stroke.R), int(stroke.G), int(stroke.B), int(stroke.A))
		drawWatermarkLayer(dc, text, opt, ascent, o[0], o[1])
	}
	dc.SetRGBA255(int(main.R), int(main.G), int(main.B), int(main.A))
	drawWatermarkLayer(dc, text, opt, ascent, 0, 0)

	return dc.Image(), nil
}

// drawWatermarkLayer 按形态绘制一层文字（描边层与主体层共用同一套定位逻辑）。
//
// 两层必须走完全相同的路径 —— 否则描边会与主体错位，看起来像重影。
func drawWatermarkLayer(dc *gg.Context, text string, opt WatermarkOptions, ascent, offX, offY float64) {
	switch opt.Type {
	case WmTypeTile:
		drawTiledText(dc, text)
	default: // WmTypePosition（含未设值的默认）
		drawPositionedText(dc, text, opt.Location, opt.Margin, ascent, offX, offY)
	}
}

// drawTiledText 全屏平铺：以图片中心为旋转中心，按网格逐条绘制。
//
// 为什么从中心旋转：gg.Rotate 默认绕原点 (0,0)，直接旋转会让内容整体飞出去。
// Translate 到中心后再旋转，绘制范围取对角线长度即可保证旋转后仍然铺满四角。
func drawTiledText(dc *gg.Context, text string) {
	w := float64(dc.Width())
	h := float64(dc.Height())
	tw, th := dc.MeasureString(text)
	if tw <= 0 || th <= 0 {
		return
	}
	gapX := tw * wmTileGapXRatio
	gapY := th * wmTileGapYRatio
	if gapX < 1 || gapY < 1 {
		return
	}

	// 旋转后要覆盖整图，半径取对角线一半；多留一格避免边角空洞
	diag := math.Hypot(w, h)
	reach := diag/2 + math.Max(gapX, gapY)

	dc.Push()
	dc.Translate(w/2, h/2)
	dc.Rotate(gg.Radians(wmTileAngleDeg))
	// 奇数行错位半格，让平铺更均匀（避免形成明显竖直裂缝）
	for row, y := 0, -reach; y <= reach; y, row = y+gapY, row+1 {
		offset := 0.0
		if row%2 == 1 {
			offset = gapX / 2
		}
		for x := -reach - offset; x <= reach; x += gapX {
			dc.DrawString(text, x, y)
		}
	}
	dc.Pop()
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

// drawPositionedText 单点定位：按九宫格锚点 + 边距内缩绘制。
//
// ⚠️ **不用 gg 的 DrawStringAnchored**：它的实现是 `x -= ax*w; y += ay*h`，
// 而内部再把这当**基线**用 —— ay=1 时基线被推到 y+h，等于把文字整体推出画布，
// 表现是「右下角水印完全看不见」。这里改成自己算基线：
//
//	九宫格 → 文字块左上角 (bx, by) → 基线 = by + ascent
func drawPositionedText(dc *gg.Context, text string, location, margin int, ascent float64, offX, offY float64) {
	w := float64(dc.Width())
	h := float64(dc.Height())
	m := float64(margin)
	if m <= 0 {
		m = wmDefaultMargin
	}
	tw, th := dc.MeasureString(text)
	if tw <= 0 || th <= 0 {
		return
	}
	ax, ay := gridAnchor(location)

	// 可绘制区域（四边内缩 m），按 anchor 比例落点
	bx := m + ax*(math.Max(0, w-2*m))
	by := m + ay*(math.Max(0, h-2*m))
	// anchor 是「文字块的对齐边」：右侧/底部对齐时要把文字块自身尺寸减掉
	if ax > 0 {
		bx -= ax * tw
	}
	if ay > 0 {
		by -= ay * th
	}
	// 防越界（文字比图还宽/高时收敛到画布内）
	bx = clampFloat(bx, 0, math.Max(0, w-tw))
	by = clampFloat(by, 0, math.Max(0, h-th))

	dc.DrawString(text, bx+offX, by+ascent+offY) // DrawString 的 y 是基线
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
func (f *Infra) watermarkOptions(up *model.Upload) (WatermarkOptions, bool) {
	if up == nil {
		return WatermarkOptions{}, false
	}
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
	if !enabled {
		return WatermarkOptions{}, false
	}

	userID := ""
	if up.UserID != nil {
		userID = *up.UserID
	}
	text := f.resolveWatermarkText(template, userID)
	if text == "" {
		return WatermarkOptions{}, false
	}
	return WatermarkOptions{
		Text:     text,
		Type:     wmType,
		Location: location,
		Opacity:  opacity,
		FontSize: fontSize,
	}, true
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
