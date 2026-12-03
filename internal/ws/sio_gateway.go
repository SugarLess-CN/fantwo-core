// Package ws —— socket.io 适配器（2026-12-02 用户指定：后端支持 socket.io）。
//
// 为什么需要它：移动端连的是 `/socket.io/?EIO=4`（socket.io v4 协议），
// 而本包此前只有原生 WebSocket 网关（/ws-message，自定义 {"event","data"} 帧）。
// 两者**线协议不同**：socket.io 先走 Engine.IO 握手（握手包 / 心跳 / 升级），
// 再在其上跑 Socket.IO 的 packet。原生 WebSocket 服务端收到这些帧只会解析失败。
// 线上实测：App 连 /socket.io/ 重试十几次全 404 → WS 从未连上 → 私信发不出去。
//
// 设计原则：**业务逻辑零改动**。本文件只做「协议转换 + 连接生命周期」，
// 复用 MsgGateway 的三个回调（Auth / Dispatch / Presence）与同一个 Hub：
//   - 鉴权：socket.io 的 handshake.auth.token / handshake.query.token
//   - 房间：socket.io 原生房间（socket.Join），等价原生的 Hub.JoinRoom
//   - 定向推送：Hub.SendToUser —— 让 REST 发私信时的推送同时到达两种协议的客户端
//   - 事件：客户端 emit(event, payload[, ack]) → Dispatch；ack 对应源端 @SubscribeMessage 的 return
//
// 线程安全：socket.io 回调在库的 goroutine 里执行；Hub 的 channel 是线程安全的。
package ws

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"net/http"

	"github.com/redis/go-redis/v9"
	sioredis "github.com/zishang520/socket.io/adapters/redis/v3"
	sioadapter "github.com/zishang520/socket.io/adapters/redis/v3/adapter"
	"github.com/zishang520/socket.io/servers/socket/v3"
	"github.com/zishang520/socket.io/v3/pkg/types"
)

// SIOGateway socket.io 协议的消息网关。
type SIOGateway struct {
	Hub      *Hub
	Auth     MsgAuthFunc
	Dispatch MsgDispatchFunc
	Presence MsgPresenceHook

	io     *socket.Server
	nsp    socket.Namespace
	mu     sync.Mutex
	bySock map[string]*sioConn // socketID → 连接态（断开时清理用）

	// distributed 是否装了 Redis adapter（多实例模式）。供健康检查 / 日志判断。
	distributed bool
}

// sioConn 单条 socket.io 连接的登记信息。
type sioConn struct {
	socketID string
	userID   string
	deviceID string
}

// NewSIOGateway 构造 socket.io 网关。path 是 Engine.IO 路径（原 NestJS 默认 /socket.io/）。
//
// 多实例（2026-12-02 用户指定）：rdb 非 nil 时装 Redis adapter —— 各实例的房间/广播经
// Redis Pub/Sub 互通，「用户 A 在实例 1、用户 B 在实例 2」也能实时收到推送。
// rdb 为 nil 时**不装 adapter，退化为单实例内存模式**，行为与之前完全一致 ——
// 降级启动（无 Redis）与本地开发不受影响。
//
// 两种模式对业务代码透明：Dispatch / Presence / MsgPublisher 都不感知。
func NewSIOGateway(hub *Hub, auth MsgAuthFunc, dispatch MsgDispatchFunc, presence MsgPresenceHook, path string, rdb redis.UniversalClient) *SIOGateway {
	if path == "" {
		path = "/socket.io/"
	}
	g := &SIOGateway{
		Hub: hub, Auth: auth, Dispatch: dispatch, Presence: presence,
		bySock: make(map[string]*sioConn),
	}
	opts := socket.DefaultServerOptions()

	// CORS 必须放开（2026-12-03 修，对齐原仓库 @WebSocketGateway({ cors: true })）。
	//
	// **不加这段会导致 App 连同都连不上**：库内部只在 `Cors != nil && Cors.Origin != nil`
	// 时才自定义 gorilla/websocket 的 CheckOrigin；否则用 gorilla **默认策略** ——
	// 要求请求头 Origin 的 host 与 Host **完全相同**，不同就 400。
	//
	// 实测（公网，同一服务）：
	//   Origin: https://testend.cerylab.com → 101（与 Host 相同）
	//   Origin: http://localhost:8080       → 400（App/H5 调试常见）
	//   Origin: http://192.168.1.5:3000     → 400（局域网真机调试）
	//   无 Origin（curl/python 客户端）      → 101 —— 所以自动化测试一直是通的，
	//                                          问题只在真实客户端上复现，极易漏掉。
	opts.SetCors(&types.Cors{
		Origin:               "*",
		Methods:              "GET,HEAD,PUT,PATCH,POST,DELETE",
		OptionsSuccessStatus: 204,
	})
	if rdb != nil {
		rc := sioredis.NewRedisClient(context.Background(), rdb)
		rc.On("error", func(args ...any) {
			// adapter 自身的 Redis 故障不能拖垮进程；只记日志，连接退化为单实例
			log.Printf("[ws] socket.io redis adapter error: %v", args)
		})
		// Parser 必须换成 JSON（2026-12-02 修）：adapter 默认用 msgpack
		// （`emitter.go` 里 `if opts.Parser() == nil { opts.SetParser(utils.MsgPack()) }`），
		// vmihailenco/msgpack 只认 `msgpack:"..."` tag，业务载荷（dto.*）只有 json tag
		// → 回退 Go 导出名 → 跨实例收到的字段变成 ID / ConversationID / SenderID，
		// 客户端 snake_case 契约被破坏。同实例不走 adapter 所以看不出来 —— 极隐蔽。
		//
		// 换 encoding/json 后 `json.Marshal` 遵守 json tag，业务载荷跨实例仍是 snake_case；
		// 库内部结构（RedisPacket / Packet / PacketOptions）都同时带 json + msgpack tag，
		// JSON 编码同样正确（RedisPacket 另有 MarshalJSON 把自身压成 [Uid, Packet, Opts]）。
		// 详见 sio_redis_json_parser.go。
		adapterOpts := &sioadapter.RedisAdapterOptions{}
		adapterOpts.SetParser(jsonParser{})
		opts.SetAdapter(&sioadapter.RedisAdapterBuilder{
			Redis: rc,
			Opts:  adapterOpts,
		})
		g.distributed = true
	}
	g.io = socket.NewServer(nil, opts)
	// 对齐原 NestJS @WebSocketGateway({ namespace: "/ws-message", path: "/socket.io/" })：
	// App 连 /socket.io/ 后在 handshake 里带 namespace "/ws-message"。
	g.nsp = g.io.Of("/ws-message", nil)

	// 连接级中间件：鉴权在 connection 事件之前完成，失败则拒绝（客户端收到 connect_error）。
	g.nsp.Use(func(s *socket.Socket, next func(*socket.ExtendedError)) {
		hs := s.Handshake()
		token := handshakeToken(hs)
		if token == "" {
			next(socket.NewExtendedError("Please log in first", map[string]any{"status_code": 401}))
			return
		}
		user, ok := g.Auth(token)
		if !ok {
			next(socket.NewExtendedError("Invalid token", map[string]any{"status_code": 401}))
			return
		}
		// 把鉴权结果挂在 socket 上，connection 回调里取回（库设计如此，避免重复校验）
		s.SetData(MsgUser(user))
		next(nil)
	})

	g.nsp.On("connection", func(args ...any) {
		if len(args) == 0 {
			return
		}
		s, ok := args[0].(*socket.Socket)
		if !ok {
			return
		}
		g.onConnect(s)
	})
	return g
}

// Distributed 是否运行在多实例模式（装了 Redis adapter）。
func (g *SIOGateway) Distributed() bool { return g != nil && g.distributed }

// Handler 返回 http.Handler，由路由层挂到 path（gin 的 r.Any(path, gin.WrapH)）。
//
// 必须用 Any 而不是 GET：Engine.IO 先用 HTTP 长轮询握手再升级 WebSocket，
// 轮询阶段会打 POST /socket.io/（EIO=4&transport=polling）。
func (g *SIOGateway) Handler() http.Handler {
	return g.io.ServeHandler(nil)
}

// handshakeToken 从 socket.io handshake 取 token：auth.token → Authorization → query.token。
// 与原生网关 extractToken 的优先级一致。
// headerValue **大小写不敏感**地取一个 handshake header（对齐原仓库 header.util.ts 的 getHeaderValue）。
//
// 为什么必须忽略大小写：原 NestJS 实现是 `name.toLowerCase()` 遍历比较，
// 而这里如果直接 `hs.Headers["Authorization"]` 就是大小写敏感 ——
// 客户端传 `authorization`（全小写，RN/uni-app 常见）时取不到 token，
// 表现是「连上了立刻被断开」，非常难排查。device-id 同理。
func headerValue(hs *socket.Handshake, name string) string {
	if hs == nil || len(hs.Headers) == 0 {
		return ""
	}
	target := strings.ToLower(name)
	for k, v := range hs.Headers {
		if strings.ToLower(k) != target {
			continue
		}
		switch val := v.(type) {
		case string:
			return strings.TrimSpace(val)
		case []string:
			if len(val) > 0 {
				return strings.TrimSpace(val[0])
			}
		}
	}
	return ""
}

func handshakeToken(hs *socket.Handshake) string {
	if hs == nil {
		return ""
	}
	if v, ok := hs.Auth["token"].(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
	}
	if v, ok := hs.Auth["authorization"].(string); ok && v != "" {
		return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
	}
	if v := headerValue(hs, "Authorization"); v != "" {
		return strings.TrimSpace(strings.TrimPrefix(v, "Bearer "))
	}
	switch q := hs.Query["token"].(type) {
	case string:
		return strings.TrimSpace(q)
	case []string:
		if len(q) > 0 {
			return strings.TrimSpace(q[0])
		}
	}
	return ""
}

// onConnect 连接建立：登记、入用户房间、上线广播、回 connected 帧、绑定事件。
func (g *SIOGateway) onConnect(s *socket.Socket) {
	incSIOConnection() // 计入 /health 的 websocket.socketio_connections
	user, _ := s.Data().(MsgUser)
	socketID := string(s.Id())
	deviceID := ""
	if hs := s.Handshake(); hs != nil {
		// 大小写不敏感：客户端可能传 device-id / Device-Id / Device-ID
		deviceID = headerValue(hs, "Device-Id")
		if deviceID == "" {
			deviceID = headerValue(hs, "X-Device-Id")
		}
	}

	g.mu.Lock()
	g.bySock[socketID] = &sioConn{socketID: socketID, userID: user.ID, deviceID: deviceID}
	g.mu.Unlock()

	// 用户专属房间（源端 client.join(String(user.id))）：定向推送靶向它
	s.Join(socket.Room(UserRoom(user.ID)))

	if g.Presence != nil {
		if becameOnline, payload := g.Presence.Connected(user.ID, socketID, deviceID); becameOnline {
			g.nsp.To(socket.Room(PresenceRoom(user.ID))).Emit(EventUserStatusChanged, payload)
		}
	}

	// connected 帧：字段与原生网关逐字一致
	_ = s.Emit(EventConnected, ConnectedPayload{
		Message: "连接成功",
		User: ConnectedUserInfo{
			ID: user.ID, Username: user.Username, Nickname: user.Nickname, Avatar: user.Avatar,
		},
	})

	s.On("disconnect", func(args ...any) { g.onDisconnect(s, user) })

	// 用通配监听把所有客户端事件收拢：连接类事件在网关闭环，业务事件转 Dispatch。
	s.OnAny(func(args ...any) {
		if len(args) == 0 {
			return
		}
		ev, _ := args[0].(string)
		if ev == "" || ev == "disconnect" {
			return
		}
		// 最后一个参数若是回调则作为 ack（对应 @SubscribeMessage 的 return 值）
		var ack func([]any, error)
		payload := json.RawMessage(nil)
		if len(args) >= 3 {
			if f, ok := args[len(args)-1].(func([]any, error)); ok {
				ack = f
				payload = toJSON(args[1])
			}
		} else if len(args) == 2 {
			payload = toJSON(args[1])
		}
		g.handle(&MsgContext{
			Hub: g.Hub, User: user, emitter: sioEmitter{g: g, s: s}, DeviceID: deviceID,
		}, ev, payload, ack)
	})
}

// onDisconnect 断开：注销、下线广播。
func (g *SIOGateway) onDisconnect(s *socket.Socket, user MsgUser) {
	decSIOConnection()
	socketID := string(s.Id())
	g.mu.Lock()
	delete(g.bySock, socketID)
	g.mu.Unlock()
	if g.Presence != nil {
		if becameOffline, uid, payload := g.Presence.Disconnected(socketID); becameOffline {
			g.nsp.To(socket.Room(PresenceRoom(uid))).Emit(EventUserStatusChanged, payload)
		}
	}
}

// sioEmitter socket.io 的推送后端（实现 MsgEmitter，与 wsEmitter 对等）。
type sioEmitter struct {
	g *SIOGateway
	s *socket.Socket
}

func (e sioEmitter) Emit(event string, data interface{}) { _ = e.s.Emit(event, data) }
func (e sioEmitter) Join(room string)                    { e.s.Join(socket.Room(room)) }
func (e sioEmitter) Leave(room string)                   { e.s.Leave(socket.Room(room)) }

// handle 连接类事件闭环 + 业务事件转 Dispatch（分支与原生网关 handle 一致）。
func (g *SIOGateway) handle(x *MsgContext, event string, data json.RawMessage, ack func([]any, error)) {
	switch event {
	case EventPing:
		if g.Presence != nil {
			g.Presence.Touch(x.User.ID, x.DeviceID)
		}
		pong := PongPayload{Message: "pong", UserID: x.User.ID, Timestamp: time.Now().Format(time.RFC3339)}
		x.Emit(EventPong, pong)
		if ack != nil {
			ack([]any{pong}, nil)
		}
		return

	case EventJoin:
		x.Join(UserRoom(x.User.ID))
		x.Emit(EventJoined, JoinedPayload{UserID: x.User.ID, Message: "成功加入房间", Room: UserRoom(x.User.ID)})
		return

	case EventLeave:
		x.Leave(UserRoom(x.User.ID))
		x.Emit(EventLeaved, JoinedPayload{UserID: x.User.ID, Message: "成功离开房间", Room: UserRoom(x.User.ID)})
		return

	case EventGetProfile:
		x.Emit(EventProfile, ProfilePayload{ID: x.User.ID, Username: x.User.Username, Nickname: x.User.Nickname, Avatar: x.User.Avatar})
		return

	case EventSubscribe, EventGetUserStatus:
		var in UserStatusInput
		_ = json.Unmarshal(data, &in)
		if in.UserID == "" {
			x.EmitError(ErrCodeStatusUserIDRequired, "userId is required")
			return
		}
		if event == EventSubscribe {
			x.Join(PresenceRoom(in.UserID))
		}
		var payload UserStatusPayload
		if g.Presence != nil {
			payload = g.Presence.Presence(in.UserID)
		}
		x.Emit(EventUserStatus, payload)
		return

	case EventUnsubscribe:
		var in UserStatusInput
		_ = json.Unmarshal(data, &in)
		if in.UserID == "" {
			x.EmitError(ErrCodeStatusUserIDRequired, "userId is required")
			return
		}
		x.Leave(PresenceRoom(in.UserID))
		return
	}

	// 业务事件：交给 handler 层注入的 Dispatch（与原生网关同一段代码）
	if g.Dispatch == nil {
		return
	}
	res, errCode := g.Dispatch(x, event, data)
	if errCode != "" {
		if ack != nil {
			ack([]any{ErrorPayload{Message: errCode, Code: errCode}}, nil)
		} else {
			x.EmitError(errCode, errCode)
		}
		return
	}
	if ack != nil && res != nil {
		ack([]any{res}, nil)
	}
}

// toJSON 任意值 → RawMessage；失败给空对象（不中断事件处理）。
func toJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage("{}")
	}
	return b
}

// SendToUser 网关级定向推送（供 MessagePublisher 适配器复用，与原生网关同名方法）。
func (g *SIOGateway) SendToUser(userID, event string, data interface{}) {
	_ = g.nsp.To(socket.Room(UserRoom(userID))).Emit(event, data)
}

// Broadcast 网关级全体推送。
func (g *SIOGateway) Broadcast(event string, data interface{}) {
	_ = g.nsp.Emit(event, data)
}

// SendToRoom 网关级房间推送。
func (g *SIOGateway) SendToRoom(room, event string, data interface{}) {
	_ = g.nsp.To(socket.Room(room)).Emit(event, data)
}
