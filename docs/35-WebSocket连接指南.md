# 35 · WebSocket / Socket.IO 连接指南

> **状态**：2026-12-03 实证完成（含 CORS 修复 `275becb`、health 修复 `617dec2`）
> **适用对象**：App / H5 / 小程序前端开发者、运维、联调测试
> **与 docs/32 的关系**：docs/32 是**原生 WebSocket** 的事件契约（逐帧实证）；
> 本文档覆盖 **socket.io 协议**（App 实际使用的协议）+ 两种协议的完整对照。
> 事件名与载荷字段**两种协议完全一致**，差异只在传输层封装。

---

## 一、连接信息速查

| 项 | 值 |
|---|---|
| **线上地址** | `https://testend.cerylab.com` |
| **本地开发** | `http://127.0.0.1:3000`（容器内）/ 宿主机映射端口见 docker-compose |
| **线上端口映射** | 宿主机 `8097` → 容器 `3000`（openresty 反代 443 → 8097） |
| **socket.io 路径** | `/socket.io/`（默认 path，**不要改**） |
| **namespace** | `/ws-message` |
| **Engine.IO 版本** | `EIO=4`（socket.io v4 协议；**v2/v3 客户端会被拒 400**） |
| **传输方式** | `polling` + `websocket`（默认先 polling 握手再升级 ws；也支持 ws-only 直连） |
| **CORS** | `Origin: *`（允许所有来源，对齐原 NestJS `cors: true`） |
| **心跳** | Engine.IO 层 `pingInterval=25000ms` / `pingTimeout=20000ms`（自动，无需业务处理） |
| **业务心跳** | 客户端可发 `ping` 事件 → 服务端回 `pong`（可选，用于刷新 presence 活跃时间） |
| **多实例** | Redis adapter（有 Redis 时自动装；无 Redis 退化单实例内存模式） |
| **健康检查** | `GET /health` → `data.websocket.socketio_connections`（当前 socket.io 在线数） |

### 1.1 两种协议端点对照

| 协议 | 端点 | 帧格式 | 适用场景 |
|---|---|---|---|
| **socket.io v4**（推荐） | `GET/POST /socket.io/?EIO=4&transport=...` | socket.io 自有编解码（事件名 + 载荷分离） | App / H5 / 小程序（用 socket.io-client） |
| **原生 WebSocket** | `GET /ws-message`（根路径）或 `GET /api/v1/ws-message` | `{"event":"<名>","data":<载荷>}` JSON 帧 | 不用 socket.io-client 的轻量客户端 |

> ⚠️ 原生 WS 的 Hub 是**进程内**的，多实例下广播不跨实例。
> socket.io 走 Redis adapter，多实例互通。**生产环境请用 socket.io**。

---

## 二、鉴权

### 2.1 token 传递（按优先级）

服务端依次尝试以下位置取 token，**第一个非空即采用**：

| 优先级 | 位置 | 示例 |
|---|---|---|
| 1 | `handshake.auth.token` | `auth: { token: "eyJ..." }` |
| 2 | `handshake.auth.authorization` | `auth: { authorization: "Bearer eyJ..." }` |
| 3 | HTTP header `Authorization`（**大小写不敏感**） | `headers: { Authorization: "Bearer eyJ..." }` |
| 4 | query `token` | `?token=eyJ...` |

- `Bearer ` 前缀**自动剥离**（有无均可）。
- token 是 REST 登录接口返回的 JWT（`POST /api/v1/user/login` → `data.token`）。
- **未提供 token → 拒绝连接**（客户端收到 `connect_error`，message = `"Please log in first"`）。
- **token 无效/过期 → 拒绝连接**（`connect_error`，message = `"Invalid token"`）。

### 2.2 device-id（可选但建议传）

| 位置 | 说明 |
|---|---|
| header `Device-Id`（大小写不敏感） | 设备唯一标识，用于 presence 多端区分 |
| header `X-Device-Id`（备选） | 同上 |

不传也能连，但同一用户多设备会被合并为一条 presence 记录。

### 2.3 鉴权失败的表现

```
socket.io-client:
  socket.on("connect_error", (err) => {
    // err.message = "Please log in first" 或 "Invalid token"
    // err.data = { status_code: 401 }
  })

原生 WS:
  连接建立后收到 {"event":"error","data":{"message":"...","code":"AUTH_FAILED"}}
  然后服务端主动断开
```

---

## 三、如何连接

### 3.1 socket.io-client（JavaScript / TypeScript / React Native）

```typescript
import { io } from "socket.io-client";

const socket = io("https://testend.cerylab.com", {
  path: "/socket.io/",          // 默认值，可省略
  transports: ["websocket"],    // 推荐：跳过 polling 直连 ws（减少一次往返）
  // transports: ["polling", "websocket"],  // 默认：先 polling 再升级（兼容性最好）
  auth: {
    token: accessToken,         // REST 登录拿到的 JWT
  },
  extraHeaders: {
    "Device-Id": deviceId,      // 可选
  },
  reconnection: true,
  reconnectionAttempts: Infinity,
  reconnectionDelay: 1000,
  reconnectionDelayMax: 5000,
});

// ★ namespace 必须指定，否则连的是 "/" 而不是 "/ws-message"
const ns = socket;  // io() 的 url 不含 namespace 时默认 "/"
// 正确写法：
const socket = io("https://testend.cerylab.com/ws-message", {
  path: "/socket.io/",
  transports: ["websocket"],
  auth: { token: accessToken },
});

socket.on("connect", () => {
  console.log("已连接, sid =", socket.id);
});

socket.on("connected", (data) => {
  // data = { message: "连接成功", user: { id, username, nickname, avatar } }
  console.log("欢迎", data.user.nickname);
});

socket.on("connect_error", (err) => {
  console.error("连接失败:", err.message);
});

socket.on("disconnect", (reason) => {
  console.log("断开:", reason);
  // reason = "io server disconnect" | "transport close" | "ping timeout" ...
});
```

> ⚠️ **namespace 写法**：`io("https://host/ws-message")` 或
> `io("https://host", { namespace: "/ws-message" })`（后者不是标准 API，用前者）。
> 如果只写 `io("https://host")`，连的是根 namespace `/`，**收不到任何业务事件**。

### 3.2 Python（python-socketio）

```python
import socketio

sio = socketio.Client()

@sio.on("connected", namespace="/ws-message")
def on_connected(data):
    print("连接成功:", data)

@sio.on("privateMessage", namespace="/ws-message")
def on_private_message(data):
    print("收到私信:", data)

sio.connect(
    "https://testend.cerylab.com",
    namespaces=["/ws-message"],
    auth={"token": access_token},
    transports=["websocket"],       # 或 ["polling", "websocket"]
    headers={"Device-Id": device_id},
    wait_timeout=15,
)
```

### 3.3 原生 WebSocket（不用 socket.io-client）

```javascript
const ws = new WebSocket(
  "wss://testend.cerylab.com/ws-message?token=" + accessToken
);

ws.onopen = () => console.log("已连接");

ws.onmessage = (e) => {
  const frame = JSON.parse(e.data);
  // frame = { event: "connected", data: { message: "连接成功", user: {...} } }
  switch (frame.event) {
    case "connected": /* ... */ break;
    case "privateMessage": /* ... */ break;
    case "error": /* ... */ break;
  }
};

// 发送事件
ws.send(JSON.stringify({
  event: "sendMessage",
  data: { content: "你好", to_user_id: "对方ID", type: "private" }
}));
```

### 3.4 curl 验证握手（运维 / 调试）

```bash
# polling 握手（应返回 0{...sid...}）
curl -s "https://testend.cerylab.com/socket.io/?EIO=4&transport=polling"

# WebSocket 直连升级（应返回 101 Switching Protocols）
curl -s -i \
  -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: $(head -c 16 /dev/urandom | base64)" \
  "https://testend.cerylab.com/socket.io/?EIO=4&transport=websocket"

# 带 Origin（模拟浏览器/H5，修复后应 101）
curl -s -o /dev/null -w "%{http_code}" \
  -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" \
  -H "Origin: http://localhost:8080" \
  "https://testend.cerylab.com/socket.io/?EIO=4&transport=websocket"
# 期望: 101
```

---

## 四、连接生命周期

```
客户端                                    服务端
  │                                         │
  │── Engine.IO 握手 (GET /socket.io/) ────→│  分配 sid
  │←── 0{"sid":"...","upgrades":[...]} ────│
  │                                         │
  │── WebSocket 升级 (可选) ──────────────→│  101 Switching Protocols
  │                                         │
  │── Socket.IO CONNECT /ws-message ──────→│  namespace 中间件鉴权
  │                                         │  ├─ token 为空 → connect_error
  │                                         │  ├─ token 无效 → connect_error
  │                                         │  └─ 通过 → 挂载 user
  │                                         │
  │                                         │  onConnect:
  │                                         │  ├─ 加入房间 {user_id}
  │                                         │  ├─ presence.Connected()
  │                                         │  │   └─ 若首次上线 → 广播 userStatusChanged
  │                                         │  └─ emit("connected", {...})
  │←── connected ─────────────────────────│
  │                                         │
  │══ 业务事件双向通信 ═══════════════════│
  │                                         │
  │── disconnect ─────────────────────────→│  onDisconnect:
  │                                         │  ├─ presence.Disconnected()
  │                                         │  │   └─ 若全部离线 → 广播 userStatusChanged
  │                                         │  └─ 清理 bySock 映射
```

### 4.1 自动加入的房间

| 房间名 | 何时加入 | 用途 |
|---|---|---|
| `{user_id}`（裸 UUID） | 连接成功时自动 | 定向推送（私信、通知、已读回执等） |
| `presence:user:{user_id}` | 客户端发 `subscribeUserStatus` 时 | 订阅某用户的在线状态变更 |

### 4.2 多端支持

同一用户可建立**多条连接**（不同设备 / 不同 tab）。
推送时遍历该用户的所有连接，**多端全部命中**。
presence 按 `(user_id, device_id)` 区分，全部设备离线才广播「离线」。

---

## 五、事件总表

### 5.1 客户端 → 服务端（emit）

#### 连接类（网关直接处理，不走业务 Dispatch）

| 事件名 | 入参 | 响应事件 | 说明 |
|---|---|---|---|
| `ping` | 无 | `pong` | 业务心跳，刷新 presence 活跃时间 |
| `join` | 无 | `joined` | 重新加入自己的房间（断线重连后一般不需要，连接时已自动加入） |
| `leave` | 无 | `leaved` | 离开自己的房间（停止接收定向推送） |
| `getProfile` | 无 | `profile` | 获取当前连接用户的简要信息 |
| `subscribeUserStatus` | `{user_id}` | `userStatus` | 订阅某用户在线状态 + 加入 presence 房间 |
| `getUserStatus` | `{user_id}` | `userStatus` | 查询某用户在线状态（**不**加入房间） |
| `unsubscribeUserStatus` | `{user_id}` | 无 | 取消订阅，离开 presence 房间 |

#### 业务类（走 Dispatch → MessageService / PrivateMessageService）

| 事件名 | 入参 | 响应事件 | ack 返回 | 说明 |
|---|---|---|---|---|
| `sendMessage` | `SendMessageInput` | `privateMessage` 或 `newMessage` | 同响应 | 发消息（私信/广播/群发） |
| `getHistory` | `{page?, limit?}` | `history` | 同响应 | 站内消息历史（分页） |
| `getPrivateConversations` | `{cursor?, limit?}` | `privateConversations` | 同响应 | 私信会话列表（游标分页） |
| `getPrivateHistory` | `{user_id, cursor?, limit?}` | `privateHistory` | 同响应 | 与某人的私信历史（游标分页） |
| `readPrivateMessages` | `{message_ids: []}` | `privateMessagesRead` | 同响应 | 批量标记私信已读 |
| `readPrivateConversation` | `{user_id}` | 无额外 emit | `ReadResultDto` | 整会话已读 |
| `recallPrivateMessage` | `{message_id, reason?}` | `privateMessageRecalled` | 同响应 | 撤回私信 |
| `getUnreadCount` | 无 | `unreadCount` | 同响应 | 获取各类未读数 |
| `markAllAsRead` | `{type?, is_broadcast?}` | `allMarkedAsRead` + `unreadCount` | 同 allMarkedAsRead | 全部已读 |
| `batchOperation` | `{message_ids: [], action}` | `batchOperationResult` | 同响应 | 批量操作（read/delete） |
| `readMessage` | `{message_id}` | `read` + `unreadCount` | `{message_id}` | 单条站内消息已读 |

> **ack 机制**：socket.io-client 的 `emit(event, data, callback)` 第三个参数是回调。
> 服务端处理完后通过 ack 返回结果（与 emit 的响应事件**内容相同**）。
> 原生 WS 没有 ack，只靠 emit 响应事件。

### 5.2 服务端 → 客户端（on）

#### 连接类

| 事件名 | 触发时机 | 载荷 |
|---|---|---|
| `connected` | 鉴权通过、房间加入后 | `ConnectedPayload` |
| `error` | 任何错误 | `ErrorPayload` |
| `pong` | 收到 `ping` | `PongPayload` |
| `joined` | 收到 `join` | `JoinedPayload` |
| `leaved` | 收到 `leave` | `JoinedPayload` |
| `profile` | 收到 `getProfile` | `ProfilePayload` |
| `userStatus` | 收到 `subscribeUserStatus` / `getUserStatus` | `UserStatusPayload` |
| `userStatusChanged` | 被订阅用户上线/离线 | `UserStatusPayload` |

#### 业务响应（对客户端请求的回复）

| 事件名 | 对应请求 | 载荷 |
|---|---|---|
| `newMessage` | `sendMessage`（广播/群发） | `MessageCreateResultDto` |
| `privateMessage` | `sendMessage`（私信） | `PrivateMessageDto` |
| `history` | `getHistory` | `{list: MessageDto[], meta: {total, page, limit, total_pages}}` |
| `privateConversations` | `getPrivateConversations` | `ConversationListDto`（`{data, list, meta}`） |
| `privateHistory` | `getPrivateHistory` | `PrivateHistoryDto`（`{data, list, meta}`） |
| `privateMessagesRead` | `readPrivateMessages` | `ReadReceiptDto` |
| `privateMessageRecalled` | `recallPrivateMessage` | `PrivateMessageDto`（is_recalled=true） |
| `unreadCount` | `getUnreadCount` / 已读操作后 | `UnreadCountDto` |
| `allMarkedAsRead` | `markAllAsRead` | `MessageCreateResultDto` |
| `batchOperationResult` | `batchOperation` | `MessageCreateResultDto` |
| `read` | `readMessage` | `{message_id}` |

#### 主动推送（REST 操作或其他用户行为触发，不需要客户端先请求）

| 事件名 | 触发场景 | 推送给谁 | 载荷 |
|---|---|---|---|
| `newMessage` | REST/WS 发私信 | 发送者 + 接收者 | `PrivateMessageDto` |
| `privateMessage` | REST/WS 发私信 | 发送者 + 接收者 | `PrivateMessageDto` |
| `privateConversationUpdated` | 新私信到达 | 会话双方 | `ConversationDto` |
| `unreadCount` | 新私信 / 已读操作 | 相关用户 | `UnreadCountDto` |
| `privateMessagesReadReceipt` | 对方读了我的私信 | 消息发送者 | `ReadReceiptDto` |
| `privateConversationRead` | 对方整会话已读 | 读者自己 | `ReadReceiptDto` |
| `privateMessageRecalled` | 对方撤回私信 | 会话双方 | `PrivateMessageDto` |
| `userStatusChanged` | 被订阅用户上/下线 | presence 房间订阅者 | `UserStatusPayload` |

> ★ **REST 发私信也会推 WS**：`POST /api/v1/message/private/send` 内部调用
> `MsgPublisher.SendToUser()`，同时推给原生 WS 和 socket.io 两种协议的在线客户端。
> 前端**不需要**轮询 REST 来检测新消息。

---

## 六、载荷结构（JSON Schema）

> 所有字段名 **snake_case**。空值规则遵循 docs/21：
> 字符串空 → `""`；数组空 → `[]`；对象/时间空 → **整个字段不传**（omitempty）。

### 6.1 ConnectedPayload（`connected` 事件）

```json
{
  "message": "连接成功",
  "user": {
    "id": "b7c9bc99-1ef7-4326-9ed4-b05803a4a57c",
    "username": "maplene",
    "nickname": "故障极其人",
    "avatar": "https://testend.cerylab.com/uploads/2026/11/30/e1/b8/xxx.jpg"
  }
}
```

### 6.2 ErrorPayload（`error` 事件）

```json
{ "message": "认证失败: token无效或已过期", "code": "AUTH_FAILED" }
```

### 6.3 PongPayload（`pong` 事件）

```json
{ "message": "pong", "user_id": "b7c9bc99-...", "timestamp": "2026-12-03T12:34:56+08:00" }
```

### 6.4 JoinedPayload（`joined` / `leaved` 事件）

```json
{ "user_id": "b7c9bc99-...", "message": "成功加入房间", "room": "b7c9bc99-..." }
```

### 6.5 ProfilePayload（`profile` 事件）

```json
{
  "id": "b7c9bc99-...",
  "username": "maplene",
  "nickname": "故障极其人",
  "avatar": "https://testend.cerylab.com/uploads/..."
}
```

### 6.6 UserStatusPayload（`userStatus` / `userStatusChanged` 事件）

```json
{
  "user_id": "b7c9bc99-...",
  "is_online": true,
  "last_seen_at": "2026-12-03T12:30:00+08:00"
}
```

`last_seen_at`：离线时有值（RFC3339），在线时**不传**（omitempty）。

### 6.7 SendMessageInput（`sendMessage` 入参）

```json
{
  "content": "你好",
  "to_user_id": "对方UUID",
  "receiver_ids": ["UUID1", "UUID2"],
  "is_broadcast": false,
  "type": "private",
  "message_kind": "text",
  "payload": {}
}
```

| 字段 | 必填 | 说明 |
|---|---|---|
| `content` | 是 | 消息正文 |
| `to_user_id` | 私信时必填 | 接收者 ID（与 receiver_ids 二选一） |
| `receiver_ids` | 群发时填 | 多个接收者 |
| `is_broadcast` | 否 | true = 全站广播（需 `message:create` 或 `message:manage` 权限） |
| `type` | 否 | `private`（默认）/ `system` / `notification` |
| `message_kind` | 否 | `text`（默认）/ `image` / `file` / `card` |
| `payload` | 否 | 透传结构（图片 URL、卡片数据等），服务端不解析 |

### 6.8 PrivateMessageDto（`privateMessage` / `newMessage` 载荷）

```json
{
  "id": "64b59ed4-...",
  "conversation_id": "2b3c4d5e-...",
  "sender_id": "9f1d2e34-...",
  "receiver_id": "1a2b3c4d-...",
  "message_kind": "text",
  "content": "在吗",
  "type": "private",
  "is_read": false,
  "is_recalled": false,
  "sender": {
    "id": "9f1d2e34-...", "username": "xiaoming",
    "nick_id": 10001234, "nick_id_str": "10001234",
    "nickname": "小明", "avatar": "https://...", "is_blocked": false
  },
  "receiver": { "..." : "同上结构" },
  "created_at": "2026-12-03T12:00:00Z",
  "updated_at": "2026-12-03T12:00:00Z"
}
```

可选字段（空时不传）：`payload`、`read_at`、`recalled_at`、`recalled_by_id`、`recall_reason`。

### 6.9 ConversationDto（`privateConversations` 列表项 / `privateConversationUpdated` 载荷）

```json
{
  "conversation_id": "2b3c4d5e-...",
  "counterpart_id": "1a2b3c4d-...",
  "counterpart": { "id": "...", "username": "...", "nickname": "...", "avatar": "..." },
  "latest_message": { "...PrivateMessageDto..." },
  "unread_count": 2,
  "last_message_at": "2026-12-03T12:00:00Z"
}
```

### 6.10 ConversationListDto / PrivateHistoryDto（游标分页）

```json
{
  "data": [ "...ConversationDto 或 PrivateMessageDto..." ],
  "list": [ "...与 data 完全相同的切片..." ],
  "meta": { "limit": 20, "has_more": true, "next_cursor": "eyJ0aW1l..." }
}
```

> `data` 与 `list` 是**同一份切片**（过渡期兼容，见 docs/32 §三）。
> 新代码请读 `list`；`data` 将在前端迁移完成后删除。

### 6.11 UnreadCountDto（`unreadCount` 载荷）

```json
{
  "personal": 3, "notification": 1, "direct": 2,
  "system": 0, "private": 5, "broadcast": 1, "total": 12
}
```

### 6.12 ReadReceiptDto（`privateMessagesRead` / `privateMessagesReadReceipt` 载荷）

```json
{
  "conversation_id": "2b3c4d5e-...",
  "sender_id": "9f1d2e34-...",
  "receiver_id": "1a2b3c4d-...",
  "message_ids": ["msg-uuid-1", "msg-uuid-2"],
  "read_at": "2026-12-03T12:05:00Z"
}
```

### 6.13 ReadResultDto（`readPrivateConversation` ack）

```json
{
  "conversation_id": "2b3c4d5e-...",
  "counterpart_id": "1a2b3c4d-...",
  "message_ids": ["..."],
  "read_at": "2026-12-03T12:05:00Z"
}
```

### 6.14 MessageCreateResultDto（`newMessage` / `allMarkedAsRead` / `batchOperationResult`）

```json
{ "success": true, "message": "消息创建成功", "data": { "...业务载荷..." } }
```

### 6.15 history 载荷（`getHistory` 响应）

```json
{
  "list": [ "...MessageDto..." ],
  "meta": { "total": 42, "page": 1, "limit": 10, "total_pages": 5 }
}
```

### 6.16 MessageUserBriefDto（内嵌于 sender / receiver / counterpart）

```json
{
  "id": "9f1d2e34-...",
  "username": "xiaoming",
  "nick_id": 10001234,
  "nick_id_str": "10001234",
  "nickname": "小明",
  "avatar": "https://cdn.example.com/a.png",
  "is_blocked": false
}
```

---

## 七、错误码

### 7.1 连接级（connect_error / 原生 WS error 帧）

| code | 含义 | 处理建议 |
|---|---|---|
| `AUTH_FAILED` | token 无效/过期/用户不存在 | 跳登录页，重新获取 token |
| （无 code，message="Please log in first"） | 未提供 token | 同上 |

### 7.2 业务级（`error` 事件 / ack 返回）

| code | 触发事件 | 含义 |
|---|---|---|
| `USER_NOT_FOUND` | 不支持的事件名 | 检查事件名拼写 |
| `NO_PERMISSION_BROADCAST` | `sendMessage` (is_broadcast=true) | 无广播权限 |
| `MESSAGE_SEND_FAILED` | `sendMessage` | 发送失败（含给自己发私信） |
| `HISTORY_FETCH_FAILED` | `getHistory` | 查询失败 |
| `PRIVATE_CONVERSATIONS_FETCH_FAILED` | `getPrivateConversations` | 查询失败 |
| `PRIVATE_HISTORY_FETCH_FAILED` | `getPrivateHistory` | 查询失败 |
| `PRIVATE_MESSAGES_READ_FAILED` | `readPrivateMessages` | 标记已读失败 |
| `PRIVATE_CONVERSATION_READ_FAILED` | `readPrivateConversation` | 整会话已读失败 |
| `PRIVATE_MESSAGE_RECALL_FAILED` | `recallPrivateMessage` | 撤回失败（超时/非本人） |
| `UNREAD_COUNT_FETCH_FAILED` | `getUnreadCount` | 查询失败 |
| `MARK_ALL_READ_FAILED` | `markAllAsRead` | 全部已读失败 |
| `BATCH_OPERATION_FAILED` | `batchOperation` | 批量操作失败 |
| `MARK_READ_FAILED` | `readMessage` | 单条已读失败 |
| `USER_STATUS_USER_ID_REQUIRED` | `subscribeUserStatus` / `getUserStatus` / `unsubscribeUserStatus` | 缺少 user_id |

---

## 八、完整交互示例

### 8.1 发私信 + 接收方实时收到

```
发送方 (A)                              服务端                              接收方 (B)
  │                                       │                                    │
  │── emit("sendMessage", {               │                                    │
  │     content: "你好",                  │                                    │
  │     to_user_id: "B的UUID",            │                                    │
  │     type: "private"                   │                                    │
  │   }, ack) ──────────────────────────→│                                    │
  │                                       │── priv.Send()                      │
  │                                       │── SendToUser(B, "newMessage") ───→│ on("newMessage")
  │                                       │── SendToUser(B, "privateMessage")→│ on("privateMessage")
  │                                       │── SendToUser(A, "newMessage") ──→│ (A 也收到)
  │                                       │── SendToUser(A, "privateMessage")│
  │                                       │── SendToUser(B, "privateConversationUpdated")→│
  │                                       │── SendToUser(A, "privateConversationUpdated")─→│
  │                                       │── SendToUser(B, "unreadCount") ─→│
  │←── emit("privateMessage", vo) ───────│                                    │
  │←── ack(vo) ─────────────────────────│                                    │
```

### 8.2 已读回执

```
B 读了 A 的私信：
  B ── emit("readPrivateMessages", {message_ids: [...]}) ──→ 服务端
  服务端 ── emit("privateMessagesReadReceipt", receipt) ──→ A（发送者收到回执）
  服务端 ── emit("privateMessagesRead", receipt) ──→ B（自己确认）
  服务端 ── emit("unreadCount", count) ──→ B
```

### 8.3 在线状态订阅

```
A 想看 B 是否在线：
  A ── emit("subscribeUserStatus", {user_id: "B"}) ──→ 服务端
  服务端 ── emit("userStatus", {user_id:"B", is_online:true}) ──→ A
  （A 加入 presence:user:B 房间）

  B 断开连接：
  服务端 ── emit("userStatusChanged", {user_id:"B", is_online:false, last_seen_at:"..."}) ──→ A

  A 取消订阅：
  A ── emit("unsubscribeUserStatus", {user_id: "B"}) ──→ 服务端
  （A 离开 presence:user:B 房间）
```

---

## 九、运维与监控

### 9.1 健康检查

```bash
curl -s https://testend.cerylab.com/health | jq .data.websocket
```

```json
{
  "connections": 0,           // 原生 WebSocket 连接数
  "rooms": 0,                 // 原生 WebSocket 房间数
  "socketio_connections": 3   // ★ socket.io 连接数（App 实际使用的协议）
}
```

### 9.2 日志排查

```bash
# 容器内看 socket.io 请求日志
docker logs --tail 200 fantwo-core-binary 2>&1 | grep "socket.io"

# 关键字段：status / query / ip / latency
# 400 = 握手被拒（检查 EIO 版本、Origin、Upgrade 头）
# 200 + transport=websocket = 升级成功
```

### 9.3 常见连接失败排查

| 现象 | 原因 | 解法 |
|---|---|---|
| `400 Unsupported protocol version` | 客户端用了 EIO=3（socket.io v2） | 升级到 socket.io-client v4 |
| `400` + 有 Origin 头 | **CORS 未放行**（2026-12-03 前的版本） | 升级到 `275becb` 之后的二进制 |
| `404` | path 写错（如 `/api/v1/socket.io/`） | 用 `/socket.io/`（根路径，不在 /api/v1 下） |
| `connect_error: Please log in first` | 没传 token | auth 里加 token |
| `connect_error: Invalid token` | token 过期/伪造 | 重新登录获取 token |
| 连上了但收不到事件 | namespace 不对（连了 `/` 而不是 `/ws-message`） | url 写 `https://host/ws-message` |
| 连上了立刻断开 | header 大小写问题（旧版本） | 升级到 `275becb`（已修大小写不敏感） |
| polling 通但 websocket 不通 | 反代没配 Upgrade 头 | nginx 加 `proxy_set_header Upgrade $http_upgrade;` |

### 9.4 nginx / openresty 反代配置要点

```nginx
location /socket.io/ {
    proxy_pass http://127.0.0.1:8097;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header X-Forwarded-Proto $scheme;
    proxy_read_timeout 86400s;   # WebSocket 长连接，不要设短超时
    proxy_send_timeout 86400s;
}
```

> 线上 openresty 已配好（实测公网 WS 升级 101）。
> 如果自建反代，**必须**转发 `Upgrade` 和 `Connection` 头，否则 ws 升级失败。

---

## 十、与原生 WebSocket 的差异对照

| 项 | socket.io（推荐） | 原生 WebSocket |
|---|---|---|
| 端点 | `/socket.io/?EIO=4` | `/ws-message` 或 `/api/v1/ws-message` |
| 帧格式 | 库自有编解码（事件名+载荷分离） | `{"event":"名","data":载荷}` |
| 发送 | `socket.emit("sendMessage", data, ack)` | `ws.send(JSON.stringify({event,data}))` |
| 接收 | `socket.on("privateMessage", handler)` | `ws.onmessage` → 解析 frame.event |
| ack | ✅ 支持（emit 第三参数回调） | ❌ 不支持 |
| 自动重连 | ✅ 客户端库内置 | ❌ 需自己实现 |
| 心跳 | ✅ Engine.IO 自动 ping/pong | ❌ 需自己发 ping 事件 |
| 多实例 | ✅ Redis adapter 跨实例广播 | ❌ 进程内 Hub，不跨实例 |
| 降级 | ✅ polling ↔ websocket 自动切换 | ❌ 只有 ws |
| 房间 | ✅ 库原生支持 | ✅ Hub 自实现 |
| 事件名 | **完全一致** | **完全一致** |
| 载荷字段 | **完全一致**（snake_case） | **完全一致** |
| 鉴权 | auth.token / header / query | query.token / header |
| CORS | ✅ Origin: *（已修） | 由 gin 全局 CORS 中间件处理 |

> **迁移建议**：如果现有客户端用原生 WS，事件处理逻辑**不需要改**（事件名和载荷一样），
> 只需要把传输层换成 socket.io-client，获得自动重连、心跳、ack、多实例支持。

---

## 十一、版本历史与已知修复

| 日期 | commit | 修复内容 |
|---|---|---|
| 2026-12-02 | `406d96e` | 引入 socket.io 支持（zishang520/socket.io v3.0.6） |
| 2026-12-02 | `0cdf4e6` | 多实例 Redis adapter + msgpack→JSON parser 修复 |
| 2026-12-03 | `617dec2` | /health 丢失 data 修复 + socket.io 连接数计入 health |
| 2026-12-03 | `275becb` | **CORS 修复**（带 Origin 的 WS 升级 400→101）+ header 大小写不敏感 |

### 已知限制

1. **原生 WS 不跨实例**：多实例部署时，原生 `/ws-message` 的广播只在当前进程内。
   App 全走 socket.io 不受影响。
2. **EIO=3 不支持**：socket.io v2 客户端（EIO=3）会被拒 400。必须用 v4 客户端。
3. **connected/profile 的 avatar 是字符串**（不是 ImageDto 对象）：
   这两个事件的载荷对齐原 NestJS 源端（只给四个字段），avatar 是绝对 URL 字符串。
   与 REST 接口的 `ImageDto{origin,large,medium,small}` 不同。
4. **last_seen_at 可能为 null**：UserStatusPayload 的 `last_seen_at` 是 `*string`，
   在线时不传（omitempty），离线时有值。docs/32 §八 已登记此遗留。

---

## 十二、快速验证脚本

```python
#!/usr/bin/env python3
"""socket.io 连接验证（需 pip install python-socketio[client]）"""
import json, sys, time, socketio

URL = "https://testend.cerylab.com"
NS = "/ws-message"
TOKEN = sys.argv[1] if len(sys.argv) > 1 else ""

sio = socketio.Client()
events = []

for ev in ["connected", "error", "pong", "profile", "userStatus",
           "privateMessage", "newMessage", "unreadCount"]:
    sio.on(ev, lambda d, e=ev: (events.append(e), print(f"  ← {e}: {json.dumps(d, ensure_ascii=False)[:120]}")), namespace=NS)

try:
    sio.connect(URL, namespaces=[NS], auth={"token": TOKEN},
                transports=["websocket"], wait_timeout=15)
    print(f"✅ 连接成功 | sid={sio.eio.sid} | transport={sio.transport()}")
    time.sleep(2)

    # 测试 ping
    sio.emit("ping", namespace=NS)
    time.sleep(1)

    # 测试 getProfile
    sio.emit("getProfile", namespace=NS)
    time.sleep(1)

    # 测试 getUnreadCount
    sio.emit("getUnreadCount", namespace=NS)
    time.sleep(1)

    print(f"✅ 收到事件: {events}")
    sio.disconnect()
    print("✅ 断开正常")
except Exception as ex:
    print(f"❌ 失败: {type(ex).__name__}: {ex}")
    sys.exit(1)
```

```bash
# 用法：先登录拿 token，再跑脚本
TOKEN=$(curl -s -X POST https://testend.cerylab.com/api/v1/user/login \
  -H "Content-Type: application/json" -H "Did: test" \
  -d '{"account":"你的用户名","password":"你的密码"}' | jq -r .data.token)

python3 verify_ws.py "$TOKEN"
```
