# F-015 — App 私信发不出去：后端只有原生 WebSocket，App 用的是 socket.io

## 元信息

| 项 | 值 |
|---|---|
| 日期 | 2026-12-02 |
| 影响面 | App 全部实时功能：私信发送/接收、会话列表、在线状态、未读数 |
| 严重级 | P0（App 端私信功能完全不可用） |
| 发现方式 | 用户反馈「私信列表怎么是空的」 |
| 状态 | 已修复，真 socket.io 客户端端到端 12/12 通过 |

## 一、现象

用户反馈私信列表是空的。排查线上：

```
GET /message/private/conversations  → 200，list 为空
private_message / private_conversation 表 → 0 行
服务器日志 → 全程没有任何 POST /message/private 记录
```

接口正常、库是空的、App 从没发成功过。关键线索在日志里：

```
GET /socket.io/?EIO=4&transport=websocket  → 404   （App 重试十几次）
GET /ws-message                             → 404
```

## 二、根因

**协议不匹配**。原 NestJS 网关是 socket.io：

```typescript
@WebSocketGateway({ namespace: "/ws-message", path: "/socket.io/" })
```

App 连 `/socket.io/?EIO=4`（socket.io v4 协议：先 Engine.IO 握手，再跑 Socket.IO packet）。
Go 重构时实现的是**原生 WebSocket**（`/ws-message`，自定义 `{"event","data"}` 帧）。

两者线协议完全不同。App 的 socket.io 握手包打到原生 WebSocket 服务端只会解析失败。

**误判记录**：第一轮只看到 `/ws-message` 404，补了根路径路由——但 App 根本不走那条，
它走 `/socket.io/`。那次修复对 App 无效。真正定位靠的是把日志里 App 的实际请求路径找出来。

## 三、修复

### 3.1 调研（大功能必查）

| 候选 | 结论 |
|---|---|
| **`zishang520/socket.io` v3.0.6** | ✅ 采用。MIT、553★、2026-10 仍在提交、支持 EIO=4 |
| `googollee/go-socket.io` | ❌ 已 **archived**、末次提交 2024-09、许可证 NOASSERTION、不支持 v4 |
| `doquangtan/socket.io-golang` | ❌ 71★，成熟度不足 |

### 3.2 架构：业务逻辑零改动

现有 `MsgGateway` 的设计本来就把业务通过三个回调注入（`Auth` / `Dispatch` / `Presence`），
ws 包不 import service。socket.io 适配器**实现同一套回调**：

```
                    ┌─ MsgGateway（原生 WS，/ws-message）
Auth / Dispatch ────┤
Presence / Hub  ────└─ SIOGateway（socket.io，/socket.io/ → namespace /ws-message）
```

关键抽象：把 `MsgContext` 的推送后端抽成 `MsgEmitter` 接口（`Emit/Join/Leave`），
原生和 socket.io 各实现一份。`Dispatch` 的签名不变，`handler/message_ws.go` 的业务代码**一行没动**。

### 3.3 双协议推送

两种协议的连接在各自的房间系统里，**互不可见**。`MsgPublisher` 加 `SIO` 字段，
`SendToUser` / `Broadcast` 两边都发——否则 App 收不到 REST 发出的私信。

### 3.4 踩的两个坑

1. **gin 不允许 `/socket.io/` 与 `/socket.io/*path` 并存**（启动 panic：catch-all wildcard conflicts）。
   只留通配那条，`*path` 匹配空串，两种形态都命中。
2. **必须用 `engine.Any`**：Engine.IO 握手先走 HTTP 长轮询（GET+POST），再升级 WebSocket。
   只注册 GET 会让 polling 模式的客户端握手失败。

## 四、验证

### 4.1 握手（App 的真实请求）

```
GET /socket.io/?EIO=4&transport=polling
→ 0{"sid":"hcbFqbcIU93cvgAAAAAAAAAA","upgrades":["websocket"],"pingInterval":25000,...}
```

修复前是 404。

### 4.2 真 socket.io 客户端端到端（`python-socketio`，与 App 同协议）

```
① 鉴权
  ✅ 无 token 被拒        connect_error: Please log in first (401)
  ✅ 伪造 token 被拒
② 连接
  ✅ A 连上并收到 connected   {"message":"连接成功","user":{"id":...}}
  ✅ B 连上并收到 connected
  ✅ connected.user.id 正确
③ ping/pong
  ✅ A ping→pong
④ App 通过 socket.io 发私信（线上一直失败的那条链路）
  ✅ sendMessage 有 ack       {"id":"6b852820-...","conversation_id":"5d695ddc-..."}
  ✅ B 实时收到 privateMessage 推送
  ✅ 推送载荷 snake_case 字段齐  keys=[content, conversation_id, created_at, id, is_read, ...]
⑤ REST 发私信 → socket.io 客户端也能收到（双协议推送）
  ✅ A 收到来自 REST 的推送
⑥ 会话列表
  ✅ getPrivateConversations 有 ack
  ✅ REST 会话列表非空

12 通过 / 0 未通过
```

### 4.3 传输模式

```
polling→websocket 升级 连上 + connected: ✅
断开后重连: ✅
```

### 4.4 质量门

```
gofmt 空 / vet 零输出 / 17 包 0 FAIL
ws 包单测 17 个（原 13 + 新增 4：handshake token 三来源 / MsgContext 传输无关 / 连接事件分支 / toJSON 兜底）
```

## 五、影响与风险

### 5.1 两种协议并存

`/ws-message`（原生）和 `/socket.io/`（socket.io）同时注册，都指向同一套 hub 和业务。
原生那条可以保留——如果有 Web 端按 docs/32 接了原生协议，不受影响。

### 5.2 单测只测了单元，没测库本身

端到端是靠 python 客户端跑的（`tmp/sio_e2e.py`，一次性），没有写进 Go 测试。
库的握手 / 房间 / ack 行为由 `zishang520/socket.io` 保证。

### 5.3 未做：Redis adapter

当前单实例，socket.io 房间在进程内存。多实例部署需要接 `adapters/redis/v3`——
App 单实例够用，扩展时再加。

### 5.4 需要前端确认

App 的事件名 / 载荷是否与 docs/32 一致。本次验证用的是源 NestJS 网关的事件名
（`sendMessage` / `privateMessage` / `getPrivateConversations`），App 是按原版写的，应该一致。
