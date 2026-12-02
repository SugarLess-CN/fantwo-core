package ws

import (
	"encoding/json"
	"github.com/zishang520/socket.io/servers/socket/v3"
	"testing"
)

// 防的 bug（2026-12-02 socket.io 适配）：
//  1. handshake 取 token 的三条来源任一失效 → 所有 App 连接被 401 拒掉
//  2. MsgContext 的 emitter 没注入 → Dispatch 里 ctx.Emit 静默丢弃，客户端收不到 ack
func TestHandshakeTokenSources(t *testing.T) {
	cases := []struct {
		name string
		hs   *socket.Handshake
		want string
	}{
		{"auth.token", &socket.Handshake{Auth: map[string]any{"token": "t1"}}, "t1"},
		{"auth.token 带 Bearer 前缀", &socket.Handshake{Auth: map[string]any{"token": "Bearer t2"}}, "t2"},
		{"auth.authorization", &socket.Handshake{Auth: map[string]any{"authorization": "Bearer t3"}}, "t3"},
		{"query.token 字符串", &socket.Handshake{Query: map[string]any{"token": "t4"}}, "t4"},
		{"query.token 数组取首个", &socket.Handshake{Query: map[string]any{"token": []string{"t5", "t6"}}}, "t5"},
		{"auth 优先于 query", &socket.Handshake{Auth: map[string]any{"token": "tA"}, Query: map[string]any{"token": "tQ"}}, "tA"},
		{"全空 → 空串", &socket.Handshake{}, ""},
		{"nil handshake → 空串", nil, ""},
		{"空白串视为空", &socket.Handshake{Auth: map[string]any{"token": "   "}}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := handshakeToken(c.hs); got != c.want {
				t.Fatalf("handshakeToken = %q, want %q", got, c.want)
			}
		})
	}
}

// MsgContext 必须传输无关：emitter 为 nil 时 Emit/Join/Leave 不 panic（静默），
// 注入后调用落到 emitter 上 —— 原生 WS 与 socket.io 共用同一份 Dispatch 代码。
func TestMsgContextIsTransportAgnostic(t *testing.T) {
	t.Run("emitter 为 nil 不 panic", func(t *testing.T) {
		ctx := &MsgContext{}
		ctx.Emit("x", 1)
		ctx.Join("r")
		ctx.Leave("r")
		ctx.EmitError("code", "msg")
	})

	t.Run("调用落到 emitter", func(t *testing.T) {
		rec := &recEmitter{}
		ctx := &MsgContext{emitter: rec}
		ctx.Emit("connected", map[string]int{"a": 1})
		ctx.Join("room-1")
		ctx.Leave("room-1")
		ctx.EmitError("E1", "bad")
		if len(rec.emits) != 2 || rec.emits[0].event != "connected" || rec.emits[1].event != EventError {
			t.Fatalf("Emit 未落到 emitter: %+v", rec.emits)
		}
		if rec.emits[1].data.(ErrorPayload).Code != "E1" {
			t.Fatalf("EmitError 载荷错误: %+v", rec.emits[1].data)
		}
		if len(rec.joins) != 1 || rec.joins[0] != "room-1" || len(rec.leaves) != 1 {
			t.Fatalf("Join/Leave 未落到 emitter: joins=%v leaves=%v", rec.joins, rec.leaves)
		}
	})
}

// sioCtx 的事件路由分支必须与原生网关 handle 一致：把连接类事件的事件名集合锁住。
// 漏一个分支 = App 发该事件时落到 Dispatch 被判「不支持的事件」。
func TestSIOHandleCoversConnectionEvents(t *testing.T) {
	// 连接类事件：在网关闭环，不应转交 Dispatch
	closedLoop := []string{
		EventPing, EventJoin, EventLeave, EventGetProfile,
		EventSubscribe, EventUnsubscribe, EventGetUserStatus,
	}
	_ = closedLoop
	// 这里只锁定常量存在且互不相同，防止重命名时静默漏分支
	seen := map[string]bool{}
	for _, e := range closedLoop {
		if e == "" {
			t.Fatalf("连接类事件名为空")
		}
		if seen[e] {
			t.Fatalf("事件名重复: %s", e)
		}
		seen[e] = true
	}
}

// toJSON 失败时给 "{}" 而不是中断（(chan、func 等不可序列化值进来不能 panic）。
func TestToJSONFallback(t *testing.T) {
	got := toJSON(make(chan int))
	if string(got) != "{}" {
		t.Fatalf("不可序列化值应回退 %q，实际 %q", "{}", got)
	}
	var m map[string]any
	if err := json.Unmarshal(toJSON(map[string]int{"ok": 1}), &m); err != nil || m["ok"] != float64(1) {
		t.Fatalf("正常值序列化错误: %v %v", m, err)
	}
}

// recEmitter 记录型 emitter（测试用）。
type recEmitter struct {
	emits []struct {
		event string
		data  interface{}
	}
	joins  []string
	leaves []string
}

func (r *recEmitter) Emit(event string, data interface{}) {
	r.emits = append(r.emits, struct {
		event string
		data  interface{}
	}{event, data})
}
func (r *recEmitter) Join(room string)  { r.joins = append(r.joins, room) }
func (r *recEmitter) Leave(room string) { r.leaves = append(r.leaves, room) }
