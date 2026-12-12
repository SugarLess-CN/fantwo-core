package infra

import (
	"encoding/json"
	"testing"
)

func boolp(b bool) *bool      { return &b }
func intp(i int) *int         { return &i }
func strp(s string) *string   { return &s }
func f64p(f float64) *float64 { return &f }

// TestWatermarkOverrideSignature 签名必须把「不同产物」分开、把「相同意图」合并。
//
// 签名进唯一索引 (hash, scene, sig)：同一张图换水印参数再传必须能存第二份；
// 而完全相同的参数必须命中同一份。这条测试锁的是去重键的正确性。
func TestWatermarkOverrideSignature(t *testing.T) {
	cases := []struct {
		name string
		a, b *WatermarkOverride
		same bool
	}{
		{"全空 vs nil 等价", &WatermarkOverride{}, nil, true},
		{"不加印 vs 默认 —— 必须不同", &WatermarkOverride{Enabled: boolp(false)}, nil, false},
		{"右上角单点 vs 左下角单点 —— 必须不同",
			&WatermarkOverride{Type: intp(2), Location: intp(3)},
			&WatermarkOverride{Type: intp(2), Location: intp(7)}, false},
		{"同参数不同字段顺序 —— 必须相同",
			&WatermarkOverride{Type: intp(2), Location: intp(3), Opacity: f64p(0.3)},
			&WatermarkOverride{Opacity: f64p(0.3), Location: intp(3), Type: intp(2)}, true},
		{"显式写成后台默认的值 vs 不传 —— 必须不同",
			&WatermarkOverride{Type: intp(WmTypeTile)}, nil, false},
		{"文字不同 —— 必须不同",
			&WatermarkOverride{Text: strp("甲")}, &WatermarkOverride{Text: strp("乙")}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sa, sb := c.a.Signature(), c.b.Signature()
			if got := sa == sb; got != c.same {
				t.Errorf("Signature 相同=%v, want %v  (a=%q b=%q)", got, c.same, sa, sb)
			}
		})
	}
	if s := (*WatermarkOverride)(nil).Signature(); s != "D" {
		t.Errorf("nil 签名应为 D，实际 %q", s)
	}
}

// TestWatermarkOverrideValidate 非法取值必须报错，不能静默纠正。
func TestWatermarkOverrideValidate(t *testing.T) {
	bad := []struct {
		name string
		o    *WatermarkOverride
	}{
		{"type=3", &WatermarkOverride{Type: intp(3)}},
		{"location=0", &WatermarkOverride{Location: intp(0)}},
		{"location=10", &WatermarkOverride{Location: intp(10)}},
		{"opacity<0", &WatermarkOverride{Opacity: f64p(-0.1)}},
		{"opacity>1", &WatermarkOverride{Opacity: f64p(1.01)}},
		{"font_size<0", &WatermarkOverride{FontSize: intp(-1)}},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			if e := c.o.Validate(); e == nil {
				t.Errorf("应报错却放行")
			}
		})
	}
	good := []*WatermarkOverride{
		nil,
		{},
		{Type: intp(1)},
		{Type: intp(2), Location: intp(1)},
		{Type: intp(2), Location: intp(9)},
		{Opacity: f64p(0)},
		{Opacity: f64p(1)},
		{FontSize: intp(0)},
		{Text: strp("")}, // 空串 = 明确不要文字，合法
	}
	for i, o := range good {
		if e := o.Validate(); e != nil {
			t.Errorf("合法用例 %d 被拒: %v", i, e)
		}
	}
}

// TestWatermarkOverrideRoundTrip 落库 JSON 必须保住「字段有没有传」。
//
// 这是整个覆盖机制的前提：解码后 Enabled 必须仍是 nil 或 *false，
// 不能变成零值 false —— 否则「没说」会被读成「要关水印」。
func TestWatermarkOverrideRoundTrip(t *testing.T) {
	in := &WatermarkOverride{Enabled: boolp(false), Type: intp(2), Location: intp(3)}
	raw := encodeWatermarkOverride(in)
	if raw == nil {
		t.Fatal("有覆盖却编码成 nil")
	}
	out := decodeWatermarkOverride(raw)
	if out == nil || out.Enabled == nil || *out.Enabled != false {
		t.Fatalf("Enabled 往返失真: %+v", out)
	}
	if out.Type == nil || *out.Type != 2 || out.Location == nil || *out.Location != 3 {
		t.Fatalf("Type/Location 往返失真: %+v", out)
	}
	// 没传的字段往返后必须仍是 nil
	if out.Text != nil || out.Opacity != nil || out.FontSize != nil {
		t.Errorf("未传字段被填了零值: %+v", out)
	}
	if in.Signature() != out.Signature() {
		t.Errorf("往返后签名变了: %q → %q", in.Signature(), out.Signature())
	}

	// 空 → 空串（列存 NULL，不写 "{}" 假装有内容）
	if encodeWatermarkOverride(&WatermarkOverride{}) != nil {
		t.Error("无覆盖应编码为 nil（jsonb 列不能存空串）")
	}
	// 损坏 JSON 不 panic、视为无覆盖
	for _, bad := range []string{"", "null", "{", "[]", "{\"enabled\":[]}"} {
		if o := decodeWatermarkOverrideStr(bad); o != nil {
			t.Errorf("损坏输入 %q 应返回 nil，实际 %+v", bad, o)
		}
	}
}

// TestWatermarkOverrideJSONFieldPresence 只传 enabled 时，其它字段反序列化后必须是 nil。
//
// 用真实 JSON 字节验证，而不是构造结构体 —— 要防的是 json 标签/类型写错。
func TestWatermarkOverrideJSONFieldPresence(t *testing.T) {
	var o WatermarkOverride
	if err := json.Unmarshal([]byte(`{"enabled":false}`), &o); err != nil {
		t.Fatal(err)
	}
	if o.Enabled == nil || *o.Enabled {
		t.Fatalf("enabled 解析错: %+v", o.Enabled)
	}
	if o.Type != nil || o.Location != nil || o.Text != nil || o.Opacity != nil || o.FontSize != nil {
		t.Errorf("未出现字段应为 nil: %+v", o)
	}
	// 空串文字必须保留为「传了空串」而不是 nil
	var o2 WatermarkOverride
	if err := json.Unmarshal([]byte(`{"text":""}`), &o2); err != nil {
		t.Fatal(err)
	}
	if o2.Text == nil {
		t.Error(`{"text":""} 的 Text 不应被读成 nil —— 空串是「明确不要文字」`)
	}
}

// TestResolveWatermarkTextOverrideNotReplaced 请求级文字不得被「回退昵称」替换。
//
// resolveWatermarkText 对无占位符的后台模板会回退成昵称；请求级文字是用户显式填的，
// 走它会被悄悄改掉。这条锁死两者是两条路径。
func TestResolveWatermarkTextOverrideNotReplaced(t *testing.T) {
	f := &Infra{} // 无 cfgSvc、无 db：昵称查不到返回空串
	if got := f.expandWatermarkPlaceholders("仅供预览", ""); got != "仅供预览" {
		t.Errorf("无占位符的显式文字被改了: %q", got)
	}
	if got := f.expandWatermarkPlaceholders("", ""); got != "" {
		t.Errorf("空串应保持为空: %q", got)
	}
	if got := f.expandWatermarkPlaceholders("{site}", ""); got != "PicArt" {
		t.Errorf("{site} 应回退默认站名: %q", got)
	}
	// 对照：后台模板路径确实会回退（这正是不能复用它的原因）
	if got := f.resolveWatermarkText("任意后台模板", ""); got != "PicArt" {
		t.Errorf("后台模板路径应回退成站名: %q", got)
	}
}
