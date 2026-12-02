// 跨实例推送载荷字段名的回归测试（2026-12-02 多实例 socket.io）。
//
// 防的 bug：Redis adapter 默认 Parser 是 msgpack，vmihailenco/msgpack 只认
// `msgpack:"..."` tag，业务载荷（dto.*）只有 json tag → 回退 Go 导出名
// （ID / ConversationID / SenderID）。同实例不走 adapter，所以只有跨实例才坏，
// 单机开发/测试永远发现不了 —— 必须在编码层直接锁住。
//
// 这里不启 Redis，只验证「Parser 行为」这一根因：
//  1. jsonParser 走 encoding/json，遵守 json tag → snake_case；
//  2. 库自带的 msgpack Parser 对照，确认它确实会退化（证明修复有意义）；
//  3. RedisAdapterOptions.SetParser 能真把 parser 传进 adapter（接线正确性）。
package ws

import (
	"encoding/json"
	"strings"
	"testing"

	sioredis "github.com/zishang520/socket.io/adapters/redis/v3"
	sioadapter "github.com/zishang520/socket.io/adapters/redis/v3/adapter"
	"github.com/zishang520/socket.io/adapters/redis/v3/emitter"
	"github.com/zishang520/socket.io/parsers/socket/v3/parser"
	"github.com/zishang520/socket.io/v3/pkg/utils"
)

// wirePayload 模拟跨实例转发的业务载荷：只有 json tag，没有 msgpack tag
// （与 dto.PrivateMessageDto 的实际情况一致 —— 这就是 bug 的根源）。
type wirePayload struct {
	ID             string `json:"id"`
	ConversationID string `json:"conversation_id"`
	SenderID       string `json:"sender_id"`
	MessageKind    string `json:"message_kind"`
	IsRead         bool   `json:"is_read"`
}

// TestJSONParserKeepsSnakeCase 修复后的 Parser 必须输出 snake_case 字段名。
//
// 这是本任务的核心断言：跨实例包经 Encode 后，Redis 里躺的必须是 snake_case。
func TestJSONParserKeepsSnakeCase(t *testing.T) {
	original := wirePayload{
		ID: "m-1", ConversationID: "c-1", SenderID: "u-1",
		MessageKind: "text", IsRead: false,
	}
	// 与 adapter 实际调用形态一致：Packet{Data: [...]} 才是真正被编码的对象
	pkt := &parser.Packet{Type: 2, Nsp: "/ws-message", Data: []any{original}}

	raw, err := jsonParser{}.Encode(pkt)
	if err != nil {
		t.Fatalf("Encode 失败: %v", err)
	}
	out := string(raw)

	// ① 必须出现 snake_case 键
	for _, k := range []string{"conversation_id", "sender_id", "message_kind", "is_read"} {
		if !strings.Contains(out, `"`+k+`"`) {
			t.Errorf("编码结果缺 snake_case 键 %q: %s", k, out)
		}
	}
	// ② 绝不能出现 Go 导出名
	for _, bad := range []string{`"ConversationID"`, `"SenderID"`, `"MessageKind"`, `"IsRead"`} {
		if strings.Contains(out, bad) {
			t.Errorf("编码结果出现 Go 导出名 %s（跨实例契约被破坏）: %s", bad, out)
		}
	}
	// ③ 包级 tag 也要是 json 名（不是 Type/Nsp）
	for _, k := range []string{`"nsp"`, `"type"`} {
		if !strings.Contains(out, k) {
			t.Errorf("编码结果缺包级键 %s: %s", k, out)
		}
	}
}

// TestJSONParserRoundTrip Decode 后能还原出原值（encoder/decoder 必须配套）。
func TestJSONParserRoundTrip(t *testing.T) {
	original := wirePayload{ID: "m-1", ConversationID: "c-1", SenderID: "u-1", MessageKind: "text"}
	pkt := &parser.Packet{Type: 2, Nsp: "/ws-message", Data: []any{original}}

	raw, err := jsonParser{}.Encode(pkt)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	var back parser.Packet
	if err := (jsonParser{}).Decode(raw, &back); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if back.Nsp != "/ws-message" || back.Type != 2 {
		t.Fatalf("包级字段未还原: nsp=%q type=%v", back.Nsp, back.Type)
	}
	data, ok := back.Data.([]any)
	if !ok || len(data) != 1 {
		t.Fatalf("Data 形状不符: %#v", back.Data)
	}
	m, ok := data[0].(map[string]any)
	if !ok {
		t.Fatalf("Data[0] 期望 map，实际 %T", data[0])
	}
	// 解码后键名同样是 snake_case（客户端拿到的就是这个）
	if m["conversation_id"] != "c-1" || m["sender_id"] != "u-1" || m["message_kind"] != "text" {
		t.Fatalf("解码值错误: %#v", m)
	}
	// 关键：解码后不能有 Go 导出名键（前端按 snake_case 取，取到 undefined）
	for _, bad := range []string{"ConversationID", "SenderID", "MessageKind"} {
		if _, has := m[bad]; has {
			t.Errorf("解码结果出现 Go 导出名 %s（前端取不到值）: %#v", bad, m)
		}
	}
}

// TestMsgPackParserRegresses 反向证明：库默认的 msgpack Parser 确实会把
// 只有 json tag 的载荷编成 Go 导出名。这条测试不是在测我们的代码，
// 而是把「为什么必须换 Parser」这个根因钉在测试里 —— 将来有人把
// SetParser 删掉，本文档化的证据仍然在。
func TestMsgPackParserRegresses(t *testing.T) {
	pkt := &parser.Packet{Type: 2, Nsp: "/ws-message",
		Data: []any{wirePayload{ID: "m-1", ConversationID: "c-1", SenderID: "u-1"}}}

	raw, err := utils.MsgPack().Encode(pkt)
	if err != nil {
		t.Fatalf("msgpack Encode 失败: %v", err)
	}
	// msgpack 是二进制，先转成可读形态再判断
	out := string(raw)
	if strings.Contains(out, "conversation_id") || strings.Contains(out, "sender_id") {
		t.Fatalf("msgpack 竟然输出了 snake_case —— 根因假设不成立，需重新调研: %q", out)
	}
	if !strings.Contains(out, "ConversationID") {
		t.Fatalf("msgpack 未输出 Go 导出名 ConversationID，根因假设不成立: %q", out)
	}
}

// TestAdapterOptionsCarriesJSONParser 接线正确性：SetParser 真的传到了 adapter。
//
// 不能只测 jsonParser 本身 —— 忘了调 SetParser 时 jsonParser 依然是好的，
// 但生产仍走 msgpack。这条断言把「接了」与「没接」区分开。
func TestAdapterOptionsCarriesJSONParser(t *testing.T) {
	// ① 不设 → 为 nil（adapter 会用 msgpack 兜底，正是 bug 的入口）
	empty := &sioadapter.RedisAdapterOptions{}
	if got := empty.Parser(); got != nil {
		t.Fatalf("未设置时 Parser 应为 nil（库会兜底 msgpack），实际 %T", got)
	}

	// ② 设成 jsonParser → 能读回来，且类型正确
	opts := &sioadapter.RedisAdapterOptions{}
	opts.SetParser(jsonParser{})
	got := opts.Parser()
	if got == nil {
		t.Fatal("SetParser 后 Parser 仍为 nil —— 接线失效，生产会继续走 msgpack")
	}
	if _, ok := got.(jsonParser); !ok {
		t.Fatalf("Parser 类型不对: %T", got)
	}
	// ③ 它必须满足库的 Parser 接口，并且直接用它编码也是 snake_case
	var p sioredis.Parser = got
	raw, err := p.Encode(&parser.Packet{Type: 2, Data: []any{wirePayload{ConversationID: "c-9"}}})
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	if !strings.Contains(string(raw), `"conversation_id":"c-9"`) {
		t.Fatalf("adapter 实际使用的 parser 输出不是 snake_case: %s", raw)
	}
}

// TestAdapterOptionsAssignKeepsParser RedisAdapterOptions.Assign 会转调
// EmitterOptions.Assign，必须保住我们自己设的 parser（而不是被默认值覆盖）。
//
// 为什么值得测：库的 Assign 只在 `data.Parser() != nil` 时复制，
// 若我们误用 DefaultRedisAdapterOptions() 再 Assign，parser 可能丢。
func TestAdapterOptionsAssignKeepsParser(t *testing.T) {
	src := &sioadapter.RedisAdapterOptions{}
	src.SetParser(jsonParser{})

	dst := &sioadapter.RedisAdapterOptions{}
	dst.Assign(src)

	got := dst.Parser()
	if got == nil {
		t.Fatal("Assign 后 Parser 丢失 —— adapter 会回退 msgpack")
	}
	if _, ok := got.(jsonParser); !ok {
		t.Fatalf("Assign 后 Parser 类型不对: %T", got)
	}
}

// TestJSONParserUsableAsEmitterOptionsParser 同一份 EmitterOptions 家族共用
// 一个 parser 字段；确认 emitter 侧（群发路径）也能承载 jsonParser。
func TestJSONParserUsableAsEmitterOptionsParser(t *testing.T) {
	eo := &emitter.EmitterOptions{}
	eo.SetParser(jsonParser{})
	if eo.Parser() == nil {
		t.Fatal("EmitterOptions 未接住 jsonParser")
	}
	raw, err := eo.Parser().Encode(map[string]any{"conversation_id": "c-1"})
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("输出不是合法 JSON: %s", raw)
	}
	if m["conversation_id"] != "c-1" {
		t.Fatalf("值不符: %#v", m)
	}
}
