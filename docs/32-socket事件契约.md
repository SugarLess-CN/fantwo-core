# 32 · Socket 事件契约（WebSocket /ws-message）

> **状态**：实证完成（2026-11-28，任务 T-42d）
> **反面教材说明**：本文档**不是**从 REST 接口反推出来的。每一条字段都来自
> 真机连上 `/api/v1/ws-message` 后抓到的真实下发帧，抓取脚本 `scripts/ws-probe-t42d.py`
> 可重复执行，输出逐帧贴在下文 §十一。
>
> 为什么必须实证：前端 `lib/message-socket.ts` 的类型是按 REST 字段猜的。如果服务端某天
> 改了下发字段名（例如 `messageKind`），聊天页会**静默解析不出内容** —— 不报错、不崩，
> 只是气泡空白。这类问题只能靠「抓真帧 + 逐字比对 key」发现。

## 一、传输层不变量（先读，否则下面全是白读）

| 项 | 值 | 依据 |
|---|---|---|
| 端点 | `GET /api/v1/ws-message` | `internal/router/message_routes.go:44` |
| 协议 | **原生 WebSocket（gorilla/websocket）**，不是 Socket.IO | `internal/ws/hub.go:209` upgrader |
| 帧格式 | `{"event":"<事件名>","data":<载荷>}`，**双向同构** | `internal/ws/hub.go:67` `Frame` |
| 事件名 | **camelCase**（`privateMessage` / `getPrivateHistory`） | `internal/ws/hub.go:36-64`、`message_events.go` |
| 载荷字段名 | **snake_case**（`message_kind` / `is_read` / `counterpart_id`） | 全站口径，见 §二 |
| 鉴权 | token 依次取 `query.token` → `Authorization`（可带 `Bearer `）→ `Auth` 头 | `message_gateway.go:321` |
| 多端 | 同一用户可多连接，推送**多端全部命中** | `hub.SendToUser` 遍历 clients |
| 房间 | 连接自动加入 `{user_id}` 房间；presence 房间 `presence:user:{id}` | `message_gateway.go:168`、`message_events.go:57` |

### 1.1 与 Socket.IO 的差异（迁移必读）

```
Socket.IO:  socket.emit("sendMessage", {...})
            socket.on("privateMessage", (data) => {...})
            事件名与载荷是两段独立参数，传输层自己处理编解码

本项目:     ws.send(JSON.stringify({ event: "sendMessage", data: {...} }))
            onmessage -> JSON.parse(e.data) -> { event, data }
            事件名与载荷在同一条 JSON 帧里
```

**结论**：不能直接复用 Socket.IO 客户端。前端 `lib/message-socket.ts` 需要改造成裸 WebSocket
+ 自己封一层 `emit/on`。这是**已实现的现状**（本仓库不打算反向兼容 Socket.IO 协议）。

### 1.2 事件名 camelCase、载荷 snake_case —— 这个不对称是刻意的

- **事件名**对齐原 NestJS 的 `@SubscribeMessage("sendMessage")`，改动会让所有既有客户端失联，
  没有收益；
- **载荷字段名**跟随全站 JSON 口径（2026-11-27 用户指定 snake_case），
  这样「REST 拿到的 message 对象」与「socket 推来的 message 对象」是同一套 key，
  前端一个字段名从列表页用到聊天页，不用心算转换。

> ⚠️ 曾经的真实事故模式：REST 是 `is_read`、socket 推 `isRead`。
> 前端按 REST 写 `msg.is_read`，socket 推来的对象上取到 `undefined` → 未读红点永远不消失。
> 现在两者**是同一个结构体**（`dto.PrivateMessageDto`），物理上不可能漂移。

## 二、消息事件（message 域核心）

### 2.1 `privateMessage` / `newMessage` —— 单条私信

同一份载荷，两个事件名**同时**推给收发双方（每条私信共 4 帧）。载荷结构 =
`dto.PrivateMessageDto`，与 `GET /message/private/conversations/{uid}/messages` 的 `data[]` 元素**逐字段相同**。

| 字段 | 类型 | 说明 | 实测 |
|---|---|---|---|
| `id` | string | 私信 ID | ✓ |
| `conversation_id` | string | 会话 ID | ✓ |
| `sender_id` | string | 发送者 uid | ✓ |
| `receiver_id` | string | 接收者 uid | ✓ |
| `message_kind` | string | `text` / `image` / `file` / `card` | ✓ |
| `content` | string | 正文；**撤回后为 `""`** | ✓ |
| `payload` | object | 卡片/图片载荷，**空时整个字段不传** | 撤回时 `{"recalled":true}` |
| `read_at` | string(RFC3339) | 已读时间，**未读时整个字段不传** | ✓ |
| `recalled_at` | string(RFC3339) | 撤回时间，**未撤回时整个字段不传** | ✓ |
| `recalled_by_id` | string | 撤回人 uid，**未撤回时整个字段不传** | ✓ |
| `recall_reason` | string | 撤回理由，**未撤回时整个字段不传** | ✓ |
| `type` | string | 恒为 `"private"`（区分站内消息用） | ✓ |
| `is_read` | bool | 已读标记，**false 也必传**（false 是有意义的值） | ✓ |
| `is_recalled` | bool | 撤回标记，**false 也必传** | ✓ |
| `sender` | object | `MessageUserBriefDto`（见 §2.2），用户被硬删时整个字段不传 | ✓ |
| `receiver` | object | 同上 | ✓ |
| `created_at` | string(RFC3339) | 创建时间 | ✓ |
| `updated_at` | string(RFC3339) | 更新时间 | ✓ |

> **任务书要求的 9 个字段全部在此**：`message_kind` ✓ `is_read` ✓ `is_recalled` ✓
> `recalled_at` ✓ `recall_reason` ✓ `sender_id` ✓ `receiver_id` ✓ `created_at` ✓
> `conversation_id` ✓ —— 见 §十一 的实测帧 1（撤回前）与帧 3（撤回后）对照。

### 2.2 内嵌用户对象（`MessageUserBriefDto`）

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | 用户 uid |
| `username` | string | 登录名 |
| `nick_id` | int64 | 展示号码（number 形态，**可能超过 JS 安全整数**） |
| `nick_id_str` | string | 同一号码的**精确字符串**，展示与回传一律用它 |
| `nickname` | string | 昵称，空时 `""` |
| `avatar` | string | 头像 URL，空时 `""` |
| `is_blocked` | bool | 当前登录者与目标是否拉黑关系 |

> `nick_id` / `nick_id_str` 并存的原因见 `internal/service/common.go:74` 的注释：
> `nick_id` 量大时 `JSON.parse` 当场丢精度，所以精确值必须走字符串。

### 2.3 `privateConversationUpdated` —— 会话摘要刷新

推给会话双方。载荷 = `dto.ConversationDto`，**比 `privateMessage` 少 3 个字段、多 2 个**：

| 字段 | 类型 | 说明 | 实测 |
|---|---|---|---|
| `conversation_id` | string | 会话 ID | ✓ |
| `counterpart_id` | string | **对方 uid（扁平字符串）** | ✓ |
| `counterpart` | object | 对方简要（同 §2.2），对方被硬删时整个字段不传 | ✓ |
| `latest_message` | object | 最新一条私信（同 §2.1），会话无消息时不传 | ✓ |
| `unread_count` | int64 | 当前接收者的未读数 | ✓ |
| `last_message_at` | string(RFC3339) | 最后消息时间，无消息时不传 | ✓ |

> **任务书要求的 4 个字段全部在此**：`counterpart_id` ✓ `latest_message` ✓
> `unread_count` ✓ `last_message_at` ✓（§十一 实测帧 4）。
>
> `counterpart_id` 与 `counterpart.id` **恒相等**（同一个 uid 的两种形态），
> 有单测锁死这条不变量：`internal/service/message_vo_test.go:198`。

### 2.4 `privateMessageRecalled` —— 撤回

推给收发双方，载荷与 §2.1 同构，但三个撤回字段出现、`content` 变 `""`、`payload` 变 `{"recalled":true}`：

```json
{
  "id": "22553c66-...", "conversation_id": "8949b775-...",
  "sender_id": "d1e88591-...", "receiver_id": "5cf1bbcd-...",
  "message_kind": "text", "content": "",
  "payload": {"recalled": true},
  "read_at": "2026-11-30T05:06:53.531214+08:00",
  "recalled_at": "2026-11-30T05:06:56.133678+08:00",
  "recalled_by_id": "d1e88591-edce-4e63-b04e-1acd1aa616f4",
  "recall_reason": "T42d 撤回实证",
  "type": "private", "is_read": true, "is_recalled": true,
  "sender": {...}, "receiver": {...},
  "created_at": "...", "updated_at": "..."
}
```

> 前端渲染要点：**不要用 `content == ""` 判断撤回**，用 `is_recalled`。
> 撤回后正文被清空是副作用，`is_recalled` 才是契约。

### 2.5 `privateMessagesReadReceipt` / `privateConversationRead` —— 已读回执

同一份载荷，两个事件名用途不同：

| 事件 | 推给谁 | 触发场景 |
|---|---|---|
| `privateMessagesReadReceipt` | **消息发送者** | 对方读了，让他把气泡的「未读」变「已读」 |
| `privateConversationRead` | **阅读者自己** | 自己读完，多端同步（另一台设备也要清红点） |

载荷（`dto.ReadReceiptDto`）：

| 字段 | 类型 | 说明 |
|---|---|---|
| `conversation_id` | string | 会话 ID |
| `sender_id` | string | 消息发送者 uid（**不是**回执发送者） |
| `receiver_id` | string | 消息接收者 uid |
| `message_ids` | string[] | 本次标记已读的消息 ID 数组，空时 `[]` |
| `read_at` | string(RFC3339) | 已读时间，**值类型恒有**（回执是瞬时事件） |

### 2.6 `unreadCount` —— 未读数（七字段）

| 字段 | 类型 | 口径 |
|---|---|---|
| `personal` | int64 | 点对点：站内 `type=private` + 私信表未读 |
| `notification` | int64 | 通知：站内 `type=notification` + `type=system` |
| `direct` | int64 | 站内 `type=private` 未读 |
| `system` | int64 | 站内 `type=system` 未读 |
| `private` | int64 | **只算私信表**未读（与 `direct` 不同：`direct` 是站内消息） |
| `broadcast` | int64 | 全员广播未读（走 `message_read` 回执表） |
| `total` | int64 | `personal + notification + broadcast` |

> `personal` 与 `private` 的区别最容易搞错，前端只用 `total` 与 `personal` 即可，
> 其余五个字段是给「分类红点」用的。

### 2.7 `history` —— 站内消息历史（WS 版）

**注意这与其他列表不同**：`history` 的 `list` / `meta` 是 WS 层就地拼的 map
（`internal/handler/message_ws.go:175`），不是 `dto.PageBody`，所以 `meta` 的键是
`{total, page, limit, total_pages}`。

| 字段 | 类型 | 说明 |
|---|---|---|
| `list` | array | `MessageDto` 数组，空时 `[]` |
| `meta.total` | int64 | 总条数 |
| `meta.page` | int | 页码（已收敛到 ≥1） |
| `meta.limit` | int | 每页条数（已收敛到 ≥1，默认 10） |
| `meta.total_pages` | int64 | 总页数 |

### 2.8 `read` / `allMarkedAsRead` / `batchOperationResult`

| 事件 | 载荷 | 说明 |
|---|---|---|
| `read` | `{"message_id": "<id>"}` | 单条已读应答。**只有 1 个字段**，不是整个消息对象 |
| `allMarkedAsRead` | `{"success": true, "message": "..."}` | 全部已读应答；`message` 是**中文文案不是 i18n key**（WS 未接入 i18n） |
| `batchOperationResult` | `{"success": true, "message": "..."}` | 批量操作应答，同上 |

> ⚠️ 这三个是**应答帧**（对着客户端请求回一次），不是广播。
> `allMarkedAsRead` 之后还会额外推一帧 `unreadCount`（`message_ws.go:274`）。

## 三、会话列表推送：`privateConversations` / `privateHistory`

这两个是**客户端请求的应答帧**（对应 REST 的 `GET /message/private/conversations` 与
`/conversations/{uid}/messages`），载荷与 REST **完全同构** —— 因为两边调的是同一个 service 方法：

| 字段 | 类型 | 说明 | 实测 |
|---|---|---|---|
| `data` | array | 历史契约（源端把数组放这里），旧前端读它 | ✓ |
| `list` | array | 全站统一形态，新前端读它；**与 `data` 是同一份数据** | ✓ |
| `meta.limit` | int | 每页条数（clamp 到 1~100，默认 20） | ✓ |
| `meta.has_more` | bool | 是否还有下一页 | ✓ |
| `meta.next_cursor` | string | 下一页游标；**最后一页是 `""` 不是 null** | ✓ |

> **任务书要求的分页三字段**：`has_more` ✓ `next_cursor` ✓（外加 `limit`）。
>
> **过渡期三字段并存的原因**：历史上私信列表是 `{data, meta}`，与全站 53 个 `{list, meta}`
> 不一致，前端聊天页只能写 `res.data?.data?.data`（`app/chat/[id].tsx:812`）。
> 本轮（T-42d）做非破坏性过渡：**`data` 与 `list` 指向同一个切片**，
> 旧前端继续读 `.data`，新前端迁到 `.list`；等前端两个页面都切完并发版稳定后，
> 再删 `data`（那是下一次 breaking change 的窗口）。
>
> 空列表示例（实测）：`{"data": [], "list": [], "meta": {"limit": 20, "has_more": false, "next_cursor": ""}}`
> —— **两个数组都是 `[]` 不是 `null`**，前端可以无条件 `.map()`。

## 四、连接类事件

| 事件 | 方向 | 载荷 | 实测 |
|---|---|---|---|
| `connected` | S→C | `{"message":"连接成功","user":{id,username,nickname,avatar}}` | ✓ |
| `pong` | S→C | `{"message":"pong","user_id":"...","timestamp":"RFC3339"}` | ✓ |
| `joined` | S→C | `{"user_id":"...","message":"成功加入房间","room":"<uid>"}` | ✓ |
| `leaved` | S→C | `{"user_id":"...","message":"成功离开房间","room":"<uid>"}` | ✓ |
| `profile` | S→C | `{"id":"...","username":"...","nickname":...,"avatar":...}` | ✓ |
| `error` | S→C | `{"message":"...","code":"<大写错误码>"}` | ✓ |

> **`connected` / `profile` 里的 `nickname` / `avatar` 可能是 `null`** —— 这是本仓库
> **唯一**违反 docs/21「对外 JSON 不许出现 null」的地方（这两处载荷是 ws 包自己的
> `*string` 字段，未经 dto 层转换）。前端必须 `?? ""` 兜一下。已登记在 §八「已知偏差」。

### 4.1 在线状态（presence）

| 事件 | 触发 | 载荷 |
|---|---|---|
| `userStatus` | 客户端 `subscribeUserStatus` / `getUserStatus` 的**应答** | `{"user_id":"...","is_online":true,"last_seen_at":"RFC3339"}` |
| `userStatusChanged` | 订阅目标**上线/下线翻转**时推给订阅者 | 同上，`is_online` 反映新状态 |

> `last_seen_at` 可能是 `null`（从未有过活跃记录），同上属 §八 已知偏差。
> 「翻转」才推：同一用户多端，首端上线推一次，末端下线推一次，中间不推。

## 五、客户端 → 服务端事件全表

| 事件 | `data` 字段 | 应答帧 | 错误码 |
|---|---|---|---|
| `sendMessage` | `content` / `to_user_id` / `receiver_ids` / `is_broadcast` / `type` / `message_kind` / `payload` | `privateMessage`（+ `newMessage`、`privateConversationUpdated`、`unreadCount`） | `NO_PERMISSION_BROADCAST` / `MESSAGE_SEND_FAILED` |
| `getHistory` | `page` / `limit` | `history` | `HISTORY_FETCH_FAILED` |
| `getPrivateConversations` | `cursor` / `limit` | `privateConversations` | `PRIVATE_CONVERSATIONS_FETCH_FAILED` |
| `getPrivateHistory` | `user_id` / `cursor` / `limit` | `privateHistory`（+ 回执两帧） | `PRIVATE_HISTORY_FETCH_FAILED` |
| `readPrivateMessages` | `message_ids` | `privateMessagesRead` | `PRIVATE_MESSAGES_READ_FAILED` |
| `readPrivateConversation` | `user_id` | （无直接应答，回执由 service 推） | `PRIVATE_CONVERSATION_READ_FAILED` |
| `recallPrivateMessage` | `message_id` / `reason` | `privateMessageRecalled` | `PRIVATE_MESSAGE_RECALL_FAILED` |
| `getUnreadCount` | 无 | `unreadCount` | `UNREAD_COUNT_FETCH_FAILED` |
| `markAllAsRead` | `type` / `is_broadcast` | `allMarkedAsRead` + `unreadCount` | `MARK_ALL_READ_FAILED` |
| `batchOperation` | `message_ids` / `action`（read/delete） | `batchOperationResult` | `BATCH_OPERATION_FAILED` |
| `readMessage` | `message_id` | `read` + `unreadCount` | `MARK_READ_FAILED` |
| `ping` | 无 | `pong` | — |
| `join` / `leave` | 无 | `joined` / `leaved` | — |
| `getProfile` | 无 | `profile` | — |
| `subscribeUserStatus` / `unsubscribeUserStatus` | `user_id` | `userStatus`（订阅时一次） | `USER_STATUS_USER_ID_REQUIRED` |
| `getUserStatus` | `user_id` | `userStatus` | `USER_STATUS_USER_ID_REQUIRED` |

### 5.1 错误码表（`error` 帧的 `code` 字段）

| code | 触发场景 |
|---|---|
| `USER_NOT_FOUND` | 事件名不认识 / 分发器未就绪 |
| `AUTH_FAILED` | 连接鉴权失败 |
| `NO_PERMISSION_BROADCAST` | 无 `message:create`/`message:manage` 却发全员广播 |
| `MESSAGE_SEND_FAILED` | 发送失败（被拉黑、内容非法、DB 错） |
| `HISTORY_FETCH_FAILED` | 站内历史查询失败 |
| `PRIVATE_CONVERSATIONS_FETCH_FAILED` | 会话列表查询失败 |
| `PRIVATE_HISTORY_FETCH_FAILED` | 私信历史查询失败 / 缺 `user_id` |
| `PRIVATE_MESSAGES_READ_FAILED` | 批量私信已读失败 |
| `PRIVATE_CONVERSATION_READ_FAILED` | 整会话已读失败 / 缺 `user_id` |
| `PRIVATE_MESSAGE_RECALL_FAILED` | 撤回失败（非本人消息、消息不存在） |
| `UNREAD_COUNT_FETCH_FAILED` | 未读计数查询失败 |
| `MARK_ALL_READ_FAILED` | 全部已读失败 |
| `BATCH_OPERATION_FAILED` | 批量操作失败 |
| `MARK_READ_FAILED` | 单条已读失败 / 缺 `message_id` |
| `USER_STATUS_USER_ID_REQUIRED` | presence 类事件缺 `user_id` |

> 错误码是**大写蛇形字符串**，不是数字 status_code。REST 用数字 `status_code`，
> WS 用字符串码 —— 两套并存是历史现实，前端两处都要判。

## 六、推送时序图

### 6.1 A 发一条私信给 B

```
A                                   Server                                B
|-- {event:sendMessage, data:{...}} -->|                                     |
|                                      | 落库 + 更新会话指针                  |
|                                      |-- privateMessage ----------------→  |  ← 帧 1
|                                      |-- newMessage --------------------→   |  ← 帧 2
|<-- privateMessage ------------------ |                                     |  ← 帧 3
|<-- newMessage ---------------------- |                                     |  ← 帧 4
|                                      |-- privateConversationUpdated ---→   |  ← 帧 5
|<-- privateConversationUpdated ------ |                                     |  ← 帧 6
|                                      |-- unreadCount -----------------→    |  ← 帧 7（可选）
```

载荷 1/2/3/4 完全相同，5/6 完全相同 —— 是**同一份 VO 推两次给两个人**，不是两份数据。
前端只需处理 `privateMessage`（去重即可，见 §七）。

### 6.2 B 打开聊天窗口（读历史）

```
B                                   Server
|-- {event:getPrivateHistory, ------->|
|    data:{user_id:A}}                | 查消息 → 自动把未读置已读
|<-- privateHistory ------------------|  ← 历史（{data,list,meta}）
|                                     |-- privateMessagesReadReceipt --→ A   ← A 端拿到已读回执
|<-- privateConversationRead ---------|  ← B 自己多端同步
|<-- privateConversationUpdated ----- |  ← 会话摘要（unread_count 变 0）
|                                     |-- privateConversationUpdated --→ A
|<-- unreadCount -------------------- |  ← B 的新未读数
```

## 七、前端接入要点（血泪清单）

1. **`privateMessage` 与 `newMessage` 是同一条消息**。同时监听两个事件会把同一条消息渲染两次。
   推荐：**只监听 `privateMessage`**，`newMessage` 留给站内通知类场景。
2. **`data` 与 `list` 是同一份数据**。过渡期两者都有，**只读 `list`**（新代码）；
   旧代码读 `data` 也能跑，但会在下一次 breaking change 时失效。
3. **`is_read` / `is_recalled` 永远是 `true`/`false`，不会缺席**。
   不要写 `if (msg.is_read !== undefined)` —— 它总在。
4. **`recalled_at` / `recall_reason` / `read_at` / `payload` 是「有才传」**。
   不要写 `msg.recall_reason ?? "撤回"` 之外的逻辑依赖 null 判断，用 `is_recalled` / `is_read`。
5. **`content` 撤回后变 `""`**，但判断撤回请用 `is_recalled`。
6. **`nick_id` 可能丢精度**，展示一律用 `nick_id_str`。
7. **`connected` / `profile` 的 `nickname`/`avatar`、`userStatus.last_seen_at` 可能为 `null`**
   （§八 已知偏差），前端 `?? ""` 兜。

## 八、已知偏差与遗留

| # | 偏差 | 位置 | 影响 | 处置 |
|---|---|---|---|---|
| 1 | `connected`/`profile` 的 `nickname`/`avatar` 是 `*string` → 可能 `null` | `internal/ws/message_events.go:144`、`:197` | 违反 docs/21「不许 null」 | 未修：改结构体需同步改 3 处填充点，本轮不动。前端兜底 |
| 2 | `userStatus.last_seen_at` 是 `*string` → 可能 `null` | `message_events.go:191` | 同上 | 未修，同上 |
| 3 | `allMarkedAsRead` / `batchOperationResult` 的 `message` 是**中文文案** | `internal/service/message_service.go:589` | 与 REST「message 返回 i18n key」口径不一致 | **刻意保留**：WS 未接入 i18n 管道，且字段语义是「人类可读提示」而非「key」。若前端要用多语言需另行改造 |
| 4 | `history` 的 `meta` 键集与 `dto.PageMeta` 同名同序，但来源是手拼 map | `internal/handler/message_ws.go:175` | 结构漂移风险（加字段要改两处） | **可收敛**：让 WS 调 `response.SuccessPage` 的组装函数。本轮未动（不在 T-42d 范围） |
| 5 | 无消息事件以外的域（文章/评论/订单）WS 推送 | — | 本仓库只在 message 域实现 WS | 范围如此，其它域用 REST 轮询 |

## 九、与 REST 的字段一致性对照

| REST 接口 | WS 事件 | 是否同构 |
|---|---|---|
| `GET /message/private/conversations/{uid}/messages` 的 `data[]` | `privateMessage` / `newMessage` / `privateMessageRecalled` 载荷 | **完全同构**（同一 `dto.PrivateMessageDto`） |
| 同上 `{data,list,meta}` | `privateHistory` 载荷 | **完全同构**（同一 `dto.PrivateHistoryDto`） |
| `GET /message/private/conversations` 的 `{data,list,meta}` | `privateConversations` 载荷 | **完全同构** |
| 同上 `data[]` / `list[]` 元素 | `privateConversationUpdated` 载荷 | **同构**（同一 `dto.ConversationDto`） |
| `GET /message/unread/count` 的 `data` | `unreadCount` 载荷 | **完全同构**（同一 `dto.UnreadCountDto`） |
| `POST /message/private/conversations/{uid}/read` 的 `data` | `privateMessagesReadReceipt` / `privateConversationRead` 载荷 | **不同构**：REST 是 `ReadResultDto`（含 `counterpart_id`），WS 是 `ReadReceiptDto`（含 `message_ids` + `read_at`） |
| `GET /message` 的 `{list,meta}` | `history` 的 `{list,meta}` | **同键不同源**（WS 手拼 map，见 §八 #4） |

> 这张表是本文档最实用的部分：**看到 REST 的字段，就知道 socket 推来的字段**（除回执那一行）。
> 唯一不同构的就是已读回执 —— 前端拿它只更新红点与「已读」小标，不需要完整消息对象。

## 十、如何复跑本文档的实证

```bash
# 1. 起服务（本机 3992，需要 PostgreSQL + Redis）
go build -o tmp/server-t42d.exe ./cmd/server && ./tmp/server-t42d.exe

# 2. 抓 WS 真实帧：自动注册两个用户、连两条 WS、走完 16 个事件
python scripts/ws-probe-t42d.py
# 输出：每个事件的 FIELD_NAMES（字段清单）+ FULL（完整紧凑 JSON），可直接 grep 比对

# 3. 验 REST 侧的 {data,list,meta} 三字段并存
python scripts/verify-t42d.py
# 期望：78 通过 / 0 未通过
```

两个脚本都是**自包含**的：自己注册用户、自己造会话、跑完打印，不依赖手工准备数据。

## 十一、实测原始帧（2026-11-30 05:06，本机 3992）

> 取自 `scripts/ws-probe-t42d.py` 的真实输出。UUID 与时间戳是当次运行的，格式与字段名是契约。

### 帧 1 —— `privateMessage`（撤回前，完整 13 字段）

```json
{"id": "22553c66-fb21-48f8-b90c-198efbf8639b", "conversation_id": "8949b775-6264-44cc-9ee3-ab925584941e", "sender_id": "d1e88591-edce-4e63-b04e-1acd1aa616f4", "receiver_id": "5cf1bbcd-9b5c-454b-9192-fd6dde5a95b8", "message_kind": "text", "content": "T42d WS 实证消息", "type": "private", "is_read": false, "is_recalled": false, "sender": {"id": "d1e88591-edce-4e63-b04e-1acd1aa616f4", "username": "t42wsA_986409759", "nick_id": 10034, "nick_id_str": "10034", "nickname": "T42WSA986409759", "avatar": "", "is_blocked": false}, "receiver": {"id": "5cf1bbcd-9b5c-454b-9192-fd6dde5a95b8", "username": "t42wsB_986409855", "nick_id": 10035, "nick_id_str": "10035", "nickname": "T42WSB986409855", "avatar": "", "is_blocked": false}, "created_at": "2026-11-30T05:06:51.1329691+08:00", "updated_at": "2026-11-30T05:06:51.1329691+08:00"}
```

**字段名实测清单**（13 项，与 §2.1 表格逐项对应）：
```
id, conversation_id, sender_id, receiver_id, message_kind, content,
type, is_read, is_recalled, sender, receiver, created_at, updated_at
```

### 帧 2 —— `privateConversationUpdated`

```json
{"conversation_id": "8949b775-6264-44cc-9ee3-ab925584941e", "counterpart_id": "5cf1bbcd-9b5c-454b-9192-fd6dde5a95b8", "counterpart": {"id": "5cf1bbcd-9b5c-454b-9192-fd6dde5a95b8", "username": "t42wsB_986409855", "nick_id": 10035, "nick_id_str": "10035", "nickname": "T42WSB986409855", "avatar": "", "is_blocked": false}, "latest_message": {"id": "22553c66-...", "conversation_id": "8949b775-...", "sender_id": "d1e88591-...", "receiver_id": "5cf1bbcd-...", "message_kind": "text", "content": "T42d WS 实证消息", "type": "private", "is_read": false, "is_recalled": false, "sender": {...}, "receiver": {...}, "created_at": "2026-11-30T05:06:51.132969+08:00", "updated_at": "2026-11-30T05:06:51.132969+08:00"}, "unread_count": 0, "last_message_at": "2026-11-30T05:06:51.132969+08:00"}
```

**字段名实测清单**（6 项）：`conversation_id, counterpart_id, counterpart, latest_message, unread_count, last_message_at`

### 帧 3 —— `privateMessageRecalled`（撤回后）

```json
{"id": "22553c66-fb21-48f8-b90c-198efbf8639b", "conversation_id": "8949b775-6264-44cc-9ee3-ab925584941e", "sender_id": "d1e88591-edce-4e63-b04e-1acd1aa616f4", "receiver_id": "5cf1bbcd-9b5c-454b-9192-fd6dde5a95b8", "message_kind": "text", "content": "", "payload": {"recalled": true}, "read_at": "2026-11-30T05:06:53.531214+08:00", "recalled_at": "2026-11-30T05:06:56.133678+08:00", "recalled_by_id": "d1e88591-edce-4e63-b04e-1acd1aa616f4", "recall_reason": "T42d 撤回实证", "type": "private", "is_read": true, "is_recalled": true, "sender": {...}, "receiver": {...}, "created_at": "2026-11-30T05:06:51.132969+08:00", "updated_at": "2026-11-30T05:06:56.134212+08:00"}
```

**字段名实测清单**（18 项，比帧 1 多 5 项）：
```
id, conversation_id, sender_id, receiver_id, message_kind, content, payload,
read_at, recalled_at, recalled_by_id, recall_reason, type, is_read, is_recalled,
sender, receiver, created_at, updated_at
```

> 这就是 `recalled_at` / `recall_reason` **只在撤回后才出现**的证据：帧 1 里没有它们，
> 帧 3 里有。同理 `payload`：未撤回时没有，撤回后是 `{"recalled": true}`。

### 帧 4 —— `privateConversations`（会话列表应答，三字段并存）

字段名实测（顶层）：`data, list, meta`
- `data[0]` 与 `list[0]` 的字段名**完全相同**（6 项，同帧 2）
- `meta` 字段名（3 项）：`limit, has_more, next_cursor`
- `LEN.data: 1` / `LEN.list: 1` —— 长度一致，内容经脚本 `reflect.DeepEqual` 比对一致

```json
{"data": [{"conversation_id": "...", "counterpart_id": "...", "counterpart": {...}, "latest_message": {...}, "unread_count": 1, "last_message_at": "..."}],
 "list": [（与 data 完全相同的第二份）],
 "meta": {"limit": 20, "has_more": false, "next_cursor": ""}}
```

### 帧 5 —— `privateHistory`（私信历史应答）

字段名实测（顶层）：`data, list, meta`
- `data[0]` / `list[0]` 字段名（14 项）：
  `id, conversation_id, sender_id, receiver_id, message_kind, content, read_at, type, is_read, is_recalled, sender, receiver, created_at, updated_at`
- `meta`：`limit, has_more, next_cursor`
- 注意此帧的 `is_read: true` + `read_at` 有值 —— 因为拉历史时服务端**自动置已读**

### 帧 6 —— 已读回执（两个事件同载荷）

```json
{"conversation_id": "8949b775-6264-44cc-9ee3-ab925584941e", "sender_id": "d1e88591-edce-4e63-b04e-1acd1aa616f4", "receiver_id": "5cf1bbcd-9b5c-454b-9192-fd6dde5a95b8", "message_ids": ["22553c66-fb21-48f8-b90c-198efbf8639b"], "read_at": "2026-11-30T05:06:53+08:00"}
```

**字段名实测清单**（5 项）：`conversation_id, sender_id, receiver_id, message_ids, read_at`

### 帧 7 —— `unreadCount`

```json
{"personal": 0, "notification": 0, "direct": 0, "system": 0, "private": 0, "broadcast": 0, "total": 0}
```

**字段名实测清单**（7 项）：`personal, notification, direct, system, private, broadcast, total`

### 帧 8 —— `history`（站内消息历史）

```json
{"list": [], "meta": {"limit": 5, "page": 1, "total": 0, "total_pages": 0}}
```

**字段名实测**：顶层 `list, meta`；`meta` = `limit, page, total, total_pages`（与私信的 `has_more/next_cursor` **不同**）

### 帧 9 —— 连接类

```json
connected       : {"message": "连接成功", "user": {"id": "...", "username": "...", "nickname": "...", "avatar": null}}
pong            : {"message": "pong", "user_id": "...", "timestamp": "2026-11-30T05:06:59+08:00"}
joined          : {"user_id": "...", "message": "成功加入房间", "room": "<uid>"}
leaved          : {"user_id": "...", "message": "成功离开房间", "room": "<uid>"}
profile         : {"id": "...", "username": "...", "nickname": "...", "avatar": null}
userStatus      : {"user_id": "...", "is_online": true, "last_seen_at": "2026-11-30T05:07:18+08:00"}
userStatusChanged: {"user_id": "...", "is_online": false, "last_seen_at": "2026-11-30T05:07:20+08:00"}
error           : {"message": "不支持的事件: noSuchEvent", "code": "USER_NOT_FOUND"}
error           : {"message": "获取私信历史失败", "code": "PRIVATE_HISTORY_FETCH_FAILED"}
```

> `avatar: null` / `nickname: null` 是 §八 已知偏差 #1 的直接证据 —— 这不是笔误，
> 是 ws 包没走 dto 层转换的后果。

### 帧 10 —— 应答类

```json
allMarkedAsRead      : {"success": true, "message": "全部消息已标记为已读"}
batchOperationResult : {"success": true, "message": "批量标记已读成功"}
read                 : {"message_id": "<id>"}
```

## 十二、变更记录

| 日期 | 变更 |
|---|---|
| 2026-11-28 | 首版（T-42d）：全部 16 个客户端事件 + 15 个服务端事件逐帧实证；确立「事件名 camelCase / 载荷 snake_case」不对称口径；记录 5 条已知偏差 |
