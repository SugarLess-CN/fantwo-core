package infra

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
)

// 请求级水印覆盖（T-53，2026-12-11 用户指定）。
//
// # 需求原文
//
// 「水印还有问题，目前的水印功能是这样的：
//	  1. 后台可以配置水印的默认设置，是否默认水印，默认水印是全图还是部分，部分的话位置在哪
//	  2. api 接口可以单独配置，水印的位置，类型，文字，还有是否添加水印」
//
// 改前只实现了 ①：所有上传一律读全局配置，请求里的水印参数被忽略
// （F-021 时甚至把「传 watermark 参数一律忽略」写进了接口文档）。
// 现在补 ②：**后台配置是默认值，单次上传可覆盖**。

// WatermarkOverride 单次上传对水印的覆盖意图。
//
// 用指针表达「客户端有没有说」—— 这是整个设计的核心：
//   - nil  → 客户端没传这个字段 → **沿用后台默认**
//   - 非 nil → 用客户端的值
//
// 不能用值类型：`enabled=false` 分不清「客户端要关水印」和「客户端没说」。
type WatermarkOverride struct {
	// Enabled 是否加水印。false 即本次上传不打水印。
	// 与「后台全局关闭」叠加：全局关 → 无论此项为何都不打（见 Resolve）。
	Enabled *bool
	// Type 形态：1=全屏平铺，2=单点定位。
	Type *int
	// Location 九宫格位置 1~9，仅 Type=2 生效。
	Location *int
	// Text 水印文字（原文，不是模板）。支持与后台模板相同的占位符：
	// {nickname} / {username} / {site}，未命中的占位符原样保留。
	Text *string
	// Opacity 不透明度 0~1。
	Opacity *float64
	// FontSize 字号像素；0 表示按图宽等比（与后台 font_size=0 同义）。
	FontSize *int
}

// IsEmpty 客户端没有提供任何覆盖字段。
func (o *WatermarkOverride) IsEmpty() bool {
	return o == nil || (o.Enabled == nil && o.Type == nil && o.Location == nil &&
		o.Text == nil && o.Opacity == nil && o.FontSize == nil)
}

// 签名：把覆盖意图编码成去重键的一部分。
//
// # 为什么必须进签名
//
// 去重按 (hash, scene, wm_signature) 查。若签名里不含水印参数，
// 同一张图先传「不加印」再传「右下角加印」会命中同一条记录 ——
// 第二次拿到的是不加印的图。与 F-013（hash+scene 复合去重）是同一类问题。
//
// 「完全沿用后台默认」与「显式指定一组具体值」即使此刻等价，签名也不同 ——
// 因为默认值会变。若两者签名相同，后台改默认后老的「默认」记录会被错的参数命中。
//
// 编码规则：D=沿用默认；E/T/L/O/F=显式值。
func (o *WatermarkOverride) Signature() string {
	if o.IsEmpty() {
		return "D"
	}
	var b strings.Builder
	if o.Enabled != nil {
		b.WriteString("E" + strconv.FormatBool(*o.Enabled))
	}
	if o.Type != nil {
		b.WriteString("T" + strconv.Itoa(*o.Type))
	}
	if o.Location != nil {
		b.WriteString("L" + strconv.Itoa(*o.Location))
	}
	if o.Text != nil {
		b.WriteString("F" + *o.Text) // F=Text(F字面)
	}
	if o.Opacity != nil {
		b.WriteString("O" + strconv.FormatFloat(*o.Opacity, 'f', -1, 64))
	}
	if o.FontSize != nil {
		b.WriteString("S" + strconv.Itoa(*o.FontSize))
	}
	return b.String()
}

// Validate 校验覆盖字段的取值范围。
//
// 非法值**报错而不是静默纠正**：客户端传 type=7 多半是 bug，
// 悄悄当成默认值会让前端以为生效了。
func (o *WatermarkOverride) Validate() *errcode.Err {
	if o == nil {
		return nil
	}
	if o.Type != nil && *o.Type != WmTypeTile && *o.Type != WmTypePosition {
		return errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, "watermark.type", "1 或 2")
	}
	if o.Location != nil && (*o.Location < 1 || *o.Location > 9) {
		return errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, "watermark.location", "1~9")
	}
	if o.Opacity != nil && (*o.Opacity < 0 || *o.Opacity > 1) {
		return errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, "watermark.opacity", "0~1")
	}
	if o.FontSize != nil && *o.FontSize < 0 {
		return errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, "watermark.font_size", ">=0")
	}
	// 文字长度上限 64 字：水印是标识不是正文；平铺时 64 字已远超一张图能清晰显示的范围。
	if o.Text != nil && len([]rune(*o.Text)) > 64 {
		return errcode.ErrBadRequest.WithKeyf(i18n.CommonInvalidParam, "watermark.text", "≤64 字")
	}
	return nil
}

// encodeWatermarkOverride 覆盖意图序列化为 jsonb 文本；无覆盖返回空串（列存 NULL）。
//
// 存的是**客户端原始意图**（哪些字段传了、值是多少），不是合并后的最终参数 ——
// 这样后台默认值变化后，补处理仍能复现「当时客户端的意图 × 当时的默认」，
// 而不是被一个快照冻死。这也正是 Signature() 把「默认」与「显式值」分开编码的原因。
// 无覆盖或序列化失败返回 nil → 列存 NULL。**绝不能返回空串**：jsonb 列收到 ” 会报
// SQLSTATE 22P02 invalid input syntax（T-53 真机踩到）。
func encodeWatermarkOverride(o *WatermarkOverride) *string {
	if o.IsEmpty() {
		return nil
	}
	b, err := json.Marshal(o)
	if err != nil {
		return nil
	}
	v := string(b)
	return &v
}

// decodeWatermarkOverride 从 jsonb 还原覆盖意图；空/损坏返回 nil（= 沿用默认）。
//
// 损坏时不报错：这一列只影响「这张图怎么打水印」，不值得让补处理整条失败。
func decodeWatermarkOverride(raw *string) *WatermarkOverride {
	if raw == nil {
		return nil
	}
	v := strings.TrimSpace(*raw)
	if v == "" || v == "null" {
		return nil
	}
	var o WatermarkOverride
	if err := json.Unmarshal([]byte(v), &o); err != nil {
		return nil
	}
	return &o
}

// decodeWatermarkOverrideStr 字符串版，仅供测试与日志用。
func decodeWatermarkOverrideStr(raw string) *WatermarkOverride {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	var o WatermarkOverride
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return nil
	}
	return &o
}
