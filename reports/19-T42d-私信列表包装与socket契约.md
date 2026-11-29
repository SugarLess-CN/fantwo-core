# 19 · T-42d 私信列表包装三字段并存 + Socket 事件契约

- **任务号**：T-42d
- **完成日期**：2026-11-28
- **执行成员**：`t42-msg`
- **输入**：`docs/backend-api-gaps.md` §三.4（列表包装不统一）、§三.5（page/limit 类型）、§三.6（socket 事件无定义）
- **产出**：`docs/32-socket事件契约.md`（498 行 / 30 KB）、`scripts/verify-t42d.py`、`scripts/ws-probe-t42d.py`

---

## 一、本轮改了什么

### 1.1 `internal/dto/message.go` —— 三个列表 DTO 加 `list` 字段

| 类型 | 改前 | 改后 | 行号 |
|---|---|---|---|
| `ConversationListDto` | `{data, meta}` | `{data, list, meta}` | 185-192 |
| `PrivateHistoryDto` | `{data, meta}` | `{data, list, meta}` | 194-198 |
| `BlockedUserListDto` | `{data}` | `{data, list}` | 251-258 |

`Data` 字段**原样保留**（不删、不改名），只新增 `List`。两个字段的 `json` tag 分别指向
`dto.ConversationDto` / `dto.PrivateMessageDto` / `dto.BlockedUserDto` 的数组，
**元素类型与 `data` 完全相同** —— swagger 里能看到两条同构的 `$ref` 数组：

```json
"dto.ConversationListDto": {
  "properties": {
    "data": {"type":"array","items":{"$ref":"#/definitions/dto.ConversationDto"}},
    "list": {"type":"array","items":{"$ref":"#/definitions/dto.ConversationDto"}},
    "meta": {"$ref":"#/definitions/dto.CursorMetaDto"}
  }
}
```

每个 DTO 上方补了长注释，写清「为什么并存」「何时删 `data`」「空值必须是 `[]`」，
避免下一个改动的人当成冗余字段删掉。

### 1.2 `internal/service/message_private_service.go` —— 三个组装函数 + 三处调用点

新增（放在 `MarkMessagesReadResultVO` 别名之后，`message_private_service.go:118-133`）：

```go
func newConversationListVO(items []ConversationVO, meta CursorMeta) *ConversationListVO {
	items = sliceOrEmpty(items)
	return &ConversationListVO{Data: items, List: items, Meta: meta}
}
func newPrivateHistoryVO(items []PrivateMessageVO, meta CursorMeta) *PrivateHistoryVO {
	items = sliceOrEmpty(items)
	return &PrivateHistoryVO{Data: items, List: items, Meta: meta}
}
func newBlockedUserListVO(items []BlockedUserVO) *BlockedUserListVO {
	items = sliceOrEmpty(items)
	return &BlockedUserListVO{Data: items, List: items}
}
```

**关键设计**：`Data` 与 `List` 赋的是**同一个切片**（不是两次独立组装）。
好处有两条：
1. 物理上不可能漂移 —— 改一个另一个跟着变；
2. 少一次内存分配与遍历。

调用点替换（4 处，全部在 `message_private_service.go`）：

| 行号 | 改前 | 改后 |
|---|---|---|
| 424（`Conversations` 末尾） | `&ConversationListVO{Data: out, Meta: meta}` | `newConversationListVO(out, meta)` |
| 438（`ConversationMessages` 空会话分支） | `&PrivateHistoryVO{Data: []PrivateMessageVO{}, Meta: ...}` | `newPrivateHistoryVO(nil, ...)` |
| 490（`ConversationMessages` 正常分支） | `&PrivateHistoryVO{Data: out, Meta: meta}` | `newPrivateHistoryVO(out, meta)` |
| 727（`Blocks` 末尾） | `&BlockedUserListVO{Data: out}` | `newBlockedUserListVO(out)` |

> 空会话分支原来手写 `[]PrivateMessageVO{}`，改后传 `nil` 由 `sliceOrEmpty` 兜底 —— 
> 行为等价，但把「空必须是 `[]`」这条规则收进了一个地方。

### 1.3 `internal/handler/message_handler.go` —— 6 处注解 `int` → `integer`

```
L125/126  page/limit query int → integer   （GET /message）
L159/160  page/limit query int → integer   （GET /message/search）
L424      limit      query int → integer   （GET /message/private/conversations）
L449      limit      query int → integer   （GET /message/private/conversations/{user_id}/messages）
```

**只改类型关键字，`example()` / `false` / 描述文字一律不动**（实现零变化）。

> 说明：swag 的 `TransToValidSchemeType` 把 `int` 与 `integer` 都归一成 `integer`
> （`swag@v1.16.6/schema.go:120-137`），所以**生成物本来就正确**（改前实测 `page`/`limit`
> 在 swagger.json 里全是 `integer`，非 integer 计数为 0）。本次改动是**源码层口径统一**，
> 让「读注解的人」和「读生成物的人」看到同一个类型名，不是因为生成物错了。

### 1.4 新增 `internal/service/message_list_wrap_test.go`（240 行 / 7 用例）

| 用例 | 锁住的不变量 |
|---|---|
| `TestConversationListVO_DataListCoexist` | 非空会话：data/list 并存、同长、`reflect.DeepEqual` 相等、meta 三项正确 |
| `TestConversationListVO_EmptyIsArray` | 传 `nil` 时 data/list 都是 `[]` 不是 `null` |
| `TestPrivateHistoryVO_DataListCoexist` | 私信历史同上 + 元素 9 个 snake_case key 逐个存在 |
| `TestPrivateHistoryVO_EmptyIsArray` | 空历史同上 |
| `TestBlockedUserListVO_DataListCoexist` | 拉黑列表无 meta，不该凭空出现 meta |
| `TestBlockedUserListVO_EmptyIsArray` | 空拉黑同上 |
| `TestListWrap_SameBackingSlice` | **改 `list[0]` 后 `data[0]` 要跟着变** —— 证明是同一份数据不是两份拷贝 |

### 1.5 新增 `docs/32-socket事件契约.md`（498 行）

**不是从 REST 反推的**。全部内容来自真机连 `/api/v1/ws-message` 抓的真实帧，
抓取脚本 `scripts/ws-probe-t42d.py` 可重复执行。文档结构：

| 章节 | 内容 |
|---|---|
| §一 | 传输层不变量（原生 WS 不是 Socket.IO、帧格式、鉴权顺序、多端） |
| §二 | 消息事件：`privateMessage`/`newMessage`/`privateConversationUpdated`/`privateMessageRecalled`/已读回执/`unreadCount`/`history`/应答类 |
| §三 | 会话列表推送 `privateConversations`/`privateHistory`（`data`+`list`+`meta`） |
| §四 | 连接类事件 + presence |
| §五 | 客户端→服务端 16 个事件全表 + 15 个错误码表 |
| §六 | 两张推送时序图 |
| §七 | 前端接入 7 条血泪清单 |
| §八 | 5 条已知偏差（含 2 处 null 违规） |
| §九 | **REST ↔ WS 字段一致性对照表**（7 行，只有已读回执不同构） |
| §十 | 如何复跑实证 |
| §十一 | 10 组实测原始帧（含字段名清单） |

### 1.6 新增两个验收脚本

- `scripts/verify-t42d.py`：REST 侧真机验收，**78 条断言**，自注册用户自造会话；
- `scripts/ws-probe-t42d.py`：WS 侧实证，连两条 WS 走完 16 个事件，每个事件打印
  `FIELD_NAMES`（字段清单）+ `FULL`（完整紧凑 JSON）。

> `ws-probe` 的 `dump()` 刻意**不做定长截断**：第一版用 `[:1600]` 截断，
> 结果 `privateConversations` 的 `meta` 与 `list` 被截掉看不见 —— 那会让
> 「字段是否存在」的结论变成假证据。改成先打字段名清单、再打完整单行 JSON。

---

## 二、功能变化（对前端/运维可见）

### 2.1 三个私信接口的 `data` 里多了 `list`

| 接口 | 改前响应 `data` | 改后响应 `data` |
|---|---|---|
| `GET /message/private/conversations` | `{"data":[...], "meta":{...}}` | `{"data":[...], "list":[...], "meta":{...}}` |
| `GET /message/private/conversations/{user_id}/messages` | 同上 | 同上 |
| `GET /message/private/blocks` | `{"data":[...]}` | `{"data":[...], "list":[...]}` |

**改前**：前端聊天页取会话列表必须写 `res.data?.data?.data`（三层），
因为外层 `data` 是统一响应壳、中层 `data` 是列表容器、内层才是数组。
全站另外 53 个分页接口是 `res.data.list`（两层），**同一个项目里两套取法**，
新人照列表页的习惯写 `res.data.data.list` 会拿到 `undefined` —— 表现为「聊天页空白但不报错」。

**改后**：两种都能取。

```js
// 旧代码（继续可用，不破坏）
const conversations = res.data?.data?.data ?? [];
// 新代码（推荐）
const conversations = res.data?.list ?? [];
```

**这是非破坏性变更**：没有字段被删除、没有字段被改名、没有响应用例会从 200 变 4xx。
唯一的新增是 `list` 键。

### 2.2 空列表从「取决于实现」变成「契约保证是 `[]`」

改前三处组装点各写各的：`Conversations` 用 `make([]ConversationVO, 0, len)`（非 nil），
`ConversationMessages` 空分支手写 `[]PrivateMessageVO{}`，`Blocks` 用 `make(...)`。
改后统一走 `sliceOrEmpty`，三处行为一致且**有单测锁死**。

### 2.3 `page`/`limit` 注解类型名统一（生成物无变化）

源码注解从 `int` 变 `integer`；`docs/swagger/swagger.json` 与根 `openapi.json`
的 `page`/`limit` 类型**改前改后都是 `integer`**，实测非 integer 计数为 0。
前端无感知。

### 2.4 socket 事件契约从「无处可查」变成「有实证文档」

改前：前端 `lib/message-socket.ts` 的字段类型是按 REST 猜的，spec 里查不到 socket 内容，
交接单 §三.6 明确问「如果服务端下发 camelCase，聊天页会静默解析不出内容」。
改后：`docs/32` 给出 15 个服务端事件的真实字段清单 + 16 个客户端事件入参 + 15 个错误码，
并且**结论是「载荷字段与 REST 完全同构」**（除已读回执那一行）。

---

## 三、配置项 / 接口清单

### 3.1 本轮改动的对外接口（4 个，全部向后兼容）

| 方法 | 路径 | 变化 | @ID |
|---|---|---|---|
| GET | `/message/private/conversations` | data 里加 `list` | `MessageController_getPrivateConversations` |
| GET | `/message/private/conversations/{user_id}/messages` | data 里加 `list` | `MessageController_getPrivateConversation` |
| GET | `/message/private/blocks` | data 里加 `list` | `MessageController_getBlockedUsers` |
| GET | `/message`、`/message/search` | 仅注解类型名，响应不变 | `MessageController_findAll` / `_search` |

### 3.2 无新增配置项

本轮不涉及任何 config key、环境变量或种子数据。

### 3.3 新增文件

| 文件 | 用途 |
|---|---|
| `docs/32-socket事件契约.md` | socket 事件契约正式文档（498 行） |
| `internal/service/message_list_wrap_test.go` | 三字段并存不变量测试（7 用例） |
| `scripts/verify-t42d.py` | REST 侧真机验收（78 断言） |
| `scripts/ws-probe-t42d.py` | WS 侧实证抓帧（16 事件） |

---

## 四、验证证据

### 4.1 代码质量门

```
$ gofmt -l internal/dto/message.go internal/service/message_private_service.go internal/service/message_list_wrap_test.go internal/handler/message_handler.go
（空输出，exit=0）

$ go build ./...
（无输出，exit=0）

$ go vet ./...
（无输出，exit=0）

$ go test ./... -count=1 > tmp/t42d-test.out 2>&1; echo "exit=$?"
exit=0

$ grep -c "^FAIL" tmp/t42d-test.out
0
```

全 23 包（含 `internal/service` / `internal/ws` / `internal/router`）全绿。

> 过程中曾出现一次 `FAIL internal/handler [build failed]` + `FAIL internal/router [build failed]`：
> 那是**另一位成员正在改 `internal/pkg/response/response.go`** 的中间态（该文件当时语法不完整，
> swag 也报了同样的 `expected declaration, found 'if'`）。等其落盘后重跑，两包均 ok，
> 全量 0 FAIL。同类情况在 `gofmt -l internal/` 里也能看到 `internal/dto/common.go`
> 与 `internal/handler/article_interaction.go` —— 两个都**不在我的写入区**，未触碰。

### 4.2 新增单测逐条输出

```
$ go test ./internal/service/ -run 'TestConversationListVO|TestPrivateHistoryVO|TestBlockedUserListVO|TestListWrap' -count=1 -v
=== RUN   TestConversationListVO_DataListCoexist
--- PASS: TestConversationListVO_DataListCoexist (0.00s)
=== RUN   TestConversationListVO_EmptyIsArray
--- PASS: TestConversationListVO_EmptyIsArray (0.00s)
=== RUN   TestPrivateHistoryVO_DataListCoexist
--- PASS: TestPrivateHistoryVO_DataListCoexist (0.00s)
=== RUN   TestPrivateHistoryVO_EmptyIsArray
--- PASS: TestPrivateHistoryVO_EmptyIsArray (0.00s)
=== RUN   TestBlockedUserListVO_DataListCoexist
--- PASS: TestBlockedUserListVO_DataListCoexist (0.00s)
=== RUN   TestBlockedUserListVO_EmptyIsArray
--- PASS: TestBlockedUserListVO_EmptyIsArray (0.00s)
=== RUN   TestListWrap_SameBackingSlice
--- PASS: TestListWrap_SameBackingSlice (0.00s)
PASS
ok  	github.com/SugarLess-CN/fantwo-core/internal/service	0.121s
```

### 4.3 swag 重新生成

```
$ "$(go env GOPATH)/bin/swag.exe" init -g cmd/server/main.go -o docs/swagger \
    --parseDependency --parseInternal --exclude tmp,internal/dto > tmp/swag.out 2>&1
swag-exit=0

$ grep -icE "unsupported|any is|cannot find|declared multiple" tmp/swag.out
0

$ python -c "..."   # 校验生成物
paths: 260 defs: 310 污染: 无
  dto.ConversationListDto → ['data', 'list', 'meta']
  dto.PrivateHistoryDto → ['data', 'list', 'meta']
  dto.BlockedUserListDto → ['data', 'list']
page/limit 非 integer: 0 []
  GET  /message → @ID MessageController_findAll
  POST /message → @ID MessageController_create
  GET  /message/search → @ID MessageController_search
  GET  /message/private/conversations → @ID MessageController_getPrivateConversations
  GET  /message/private/conversations/{user_id}/messages → @ID MessageController_getPrivateConversation
  GET  /message/private/blocks → @ID MessageController_getBlockedUsers
```

`definitions` 无 `tmp_` 污染；三个 DTO 的新字段都进了 swagger；`@ID` 全部符合
`<Controller>_<method>` 口径。

### 4.4 真机验收（REST，78 条断言全过）

```
$ go build -o tmp/server-t42d-new.exe ./cmd/server   # 注解改动后的最新二进制
$ ./tmp/server-t42d-new.exe &
$ python scripts/verify-t42d.py > tmp/verify-t42d.out 2>&1; echo "exit=$?"
exit=0

$ head -3 tmp/verify-t42d.out
=== T-42d 真机验收 http://127.0.0.1:3992 ===
  用户 A=18a176d9-6030-41da-b862-63cb3ade023c  用户 B=dfb8ec58-30dc-4cbd-9fe5-648ee1ca01a6
  ✓ 空会话列表 http=200

$ tail -3 tmp/verify-t42d.out
  ✓ /message 仍是 {list, meta}
  ✓ /message 未被加上 data 字段（避免与私信包装混淆）

78 通过 / 0 未通过
```

覆盖的断言分十组：

| 组 | 断言内容 |
|---|---|
| ① 空会话列表 | data/list 都在、都不是 null、都 `== []`、meta 三字段在、响应无 `:null` |
| ② 非空会话列表 | 同上 + 恰好 1 条 + `counterpart_id == 对方 uid` + `latest_message` 7 个 snake_case key |
| ③ 非空私信历史 | 同上 + content 正确 + meta 在 |
| ④ 空私信历史 | data/list 都 `== []` |
| ⑤ 拉黑列表（空/非空） | 同上 + 不带 meta + `blocked_user.id` 是被拉黑者 |
| ⑥ 对照组 | `/message` 仍是 `{list, meta}`，**没有**被误加 `data` 字段 |
| ⑦ REST 元素字段 | 私信元素含 `message_kind`/`is_read`/`is_recalled`/`sender_id`/`receiver_id`/`created_at`/`conversation_id` |
| ⑧ 响应无 null | 每个响应体都扫 `:null`，0 命中（docs/21） |

### 4.5 真机真相：三字段实测原始响应

**空列表**（`GET /message/private/conversations`，新注册用户无会话）：

```json
{
  "message": "common.ok",
  "status_code": 0,
  "data": {
    "data": [],
    "list": [],
    "meta": {
      "limit": 20,
      "has_more": false,
      "next_cursor": ""
    }
  },
  "trace_id": "3b1c8679-03dd-41b5-a7fb-84a2d294ebde",
  "timestamp": 1795986267435
}
```

> `data` 与 `list` 都是 `[]`（不是 `null`），`next_cursor` 是 `""`（不是 `null`）。

**非空列表**（A 给 B 发一条后）：

```
data_len: 1      list_len: 1      data==list: true
meta: {"limit": 20, "has_more": false, "next_cursor": ""}
list[0]: {
  "conversation_id": "c04cce49-13fb-441a-a90b-97e3979ba86b",
  "counterpart_id": "9159a43d-e897-48ba-92fc-3c52d0973475",
  "counterpart": {"id": "9159a43d-...", "username": "t42dev2_986267279",
                  "nick_id": 10027, "nick_id_str": "10027",
                  "nickname": "T42DEV2986267279", "avatar": "", "is_blocked": false},
  "latest_message": {"id": "460a140e-...", "conversation_id": "c04cce49-...",
                     "sender_id": "e58ec1ac-...", "receiver_id": "9159a43d-...",
                     "message_kind": "text", "content": "T42d 证据消息",
                     "type": "private", "is_read": false, "is_recalled": false,
                     "sender": {...}, "receiver": {...},
                     "created_at": "2026-11-30T05:04:27.445603+08:00",
                     "updated_at": "2026-11-30T05:04:27.445603+08:00"},
  "unread_count": 0,
  "last_message_at": "2026-11-30T05:04:27.445603+08:00"
}
```

`data == list` 为 `true`，两者内容逐字节相同（脚本用 Python `==` 比对，单测用
`reflect.DeepEqual` 比对）。

### 4.6 WS 实证（16 个事件逐帧抓取）

```
$ python scripts/ws-probe-t42d.py > tmp/ws-probe.out 2>&1; echo "exit=$?"
exit=0

$ grep -E "^--- |FIELD_NAMES|^LEN\." tmp/ws-probe.out
--- connected (A) ---
FIELD_NAMES: ["message", "user"]
--- privateMessage (to A) ---
FIELD_NAMES: ["id", "conversation_id", "sender_id", "receiver_id", "message_kind",
              "content", "type", "is_read", "is_recalled", "sender", "receiver",
              "created_at", "updated_at"]
--- privateConversationUpdated (to A) ---
FIELD_NAMES: ["conversation_id", "counterpart_id", "counterpart", "latest_message",
              "unread_count", "last_message_at"]
--- privateConversations (to B) ---
FIELD_NAMES: ["data", "list", "meta"]
LEN.data: 1
LEN.list: 1
FIELD_NAMES.meta: ["limit", "has_more", "next_cursor"]
--- privateHistory (to B) ---
FIELD_NAMES: ["data", "list", "meta"]
LEN.data: 1
LEN.list: 1
FIELD_NAMES.meta: ["limit", "has_more", "next_cursor"]
--- privateMessagesReadReceipt (to A) ---
FIELD_NAMES: ["conversation_id", "sender_id", "receiver_id", "message_ids", "read_at"]
--- unreadCount (getUnreadCount 应答) ---
FIELD_NAMES: ["personal", "notification", "direct", "system", "private", "broadcast", "total"]
--- privateMessageRecalled (to A) ---
FIELD_NAMES: ["id", "conversation_id", "sender_id", "receiver_id", "message_kind",
              "content", "payload", "read_at", "recalled_at", "recalled_by_id",
              "recall_reason", "type", "is_read", "is_recalled", "sender", "receiver",
              "created_at", "updated_at"]
--- history (to B) ---
FIELD_NAMES: ["list", "meta"]
FIELD_NAMES.meta: ["limit", "page", "total", "total_pages"]
--- pong / joined / profile / userStatus / leaved ---
FIELD_NAMES: ["message", "user_id", "timestamp"]
FIELD_NAMES: ["user_id", "message", "room"]
FIELD_NAMES: ["id", "username", "nickname", "avatar"]
FIELD_NAMES: ["user_id", "is_online", "last_seen_at"]
FIELD_NAMES: ["user_id", "message", "room"]
```

**任务书要求逐项对照**：

| 要求字段 | 实测所在事件 | 实测值 |
|---|---|---|
| `message_kind` | `privateMessage` / `privateMessageRecalled` | `"text"` |
| `is_read` | 同上 | `false` / `true` |
| `is_recalled` | 同上 | `false` / `true` |
| `recalled_at` | `privateMessageRecalled` | `"2026-11-30T05:06:56.133678+08:00"` |
| `recall_reason` | `privateMessageRecalled` | `"T42d 撤回实证"` |
| `sender_id` | 同上 | uid |
| `receiver_id` | 同上 | uid |
| `created_at` | 同上 | RFC3339 |
| `conversation_id` | 同上 | uuid |
| `counterpart_id` | `privateConversationUpdated` / `privateConversations` | uid |
| `latest_message` | 同上 | 完整消息对象 |
| `unread_count` | 同上 | `0` / `1` |
| `last_message_at` | 同上 | RFC3339 |
| `has_more` | `privateConversations` / `privateHistory` 的 `meta` | `false` |
| `next_cursor` | 同上 | `""` |

**全部 15 个要求字段均在真实帧上实测到，无一靠推断。**

额外抓到（任务书未要求但同属契约）：

```
error              : {"message": "不支持的事件: noSuchEvent", "code": "USER_NOT_FOUND"}
error              : {"message": "获取私信历史失败", "code": "PRIVATE_HISTORY_FETCH_FAILED"}
userStatus         : {"user_id": "...", "is_online": true,  "last_seen_at": "2026-11-30T05:07:18+08:00"}
userStatusChanged  : {"user_id": "...", "is_online": false, "last_seen_at": "2026-11-30T05:07:20+08:00"}
allMarkedAsRead    : {"success": true, "message": "全部消息已标记为已读"}
batchOperationResult: {"success": true, "message": "批量标记已读成功"}
read               : {"message_id": "..."}
connected          : {"message": "连接成功", "user": {"id": "...", "nickname": "...", "avatar": null}}
```

### 4.7 环境复原

- 测试进程已停（`taskkill //PID 212220 //F`），端口 3992 已释放后重启最新二进制再验一次，
  验完保持运行供 lead 复核；
- `tmp/server-t42d.exe` / `tmp/server-t42d-new.exe` 为编译产物，按 AGENTS「tmp/ 清理规则」属必删项，
  留在 tmp/（gitignore）待本轮收尾统一清理；
- 测试用户（`t42d*` / `t42ws*` / `t42pres*` / `t42err*` 前缀，约 20 个）留在本地库，
  **不进 git、不影响前端联调**；如需清理：
  `docker exec postgre psql -U postgres -d fantwo_core -c "DELETE FROM \"user\" WHERE username LIKE 't42%'"`。

---

## 五、遗留与风险

### 5.1 本轮刻意不做（需 lead / 前端决策）

| # | 事项 | 为什么不做 | 建议 |
|---|---|---|---|
| R1 | **删掉 `data` 字段** | 直接删是 breaking change，旧前端聊天页当场空白 | 等前端两个聊天页都迁到 `.list` 且发版稳定，再作为独立 breaking change 发布。已在 DTO 注释与 docs/32 §三写明 |
| R2 | `connected`/`profile` 的 `nickname`/`avatar` 返 `null` | 违反 docs/21，但改结构体需同步改 3 处填充点（`message_gateway.go:179`、`:245`、`ConnectedUserInfo`/`ProfilePayload` 两个结构体） | 属 message 域，但会动 `internal/ws/message_events.go` 的公开契约。已登记在 docs/32 §八 #1，本轮不改 |
| R3 | `userStatus.last_seen_at` 返 `null` | 同上（`*string`） | 同上，docs/32 §八 #2 |
| R4 | `history` 的 `meta` 是手拼 map，与 `dto.PageMeta` 同键不同源 | 收敛要改 `handler/message_ws.go:175`，跨 handler 层的结构重构 | 建议下一轮让 WS 复用 `response.SuccessPage` 的组装逻辑。docs/32 §八 #4 |
| R5 | `allMarkedAsRead`/`batchOperationResult` 的 `message` 是中文文案 | WS 未接入 i18n 管道；改成 key 会让前端拿到 `"message.marked_read"` 这种不可读字符串 | **刻意保留**，docs/32 §八 #3 已说明 |

### 5.2 需要通知前端的两件事

1. **推荐迁移到 `res.data?.list`**，`data` 保留但已标为过渡字段。
   两个目标文件：`app/chat/index.tsx`（会话列表）、`app/chat/[id].tsx:812`（聊天页）。
2. **socket 载荷是 snake_case**（`is_read` 不是 `isRead`），与 REST 完全同构；
   事件名仍是 camelCase。完整清单见 `docs/32`，尤其是 §七「前端接入 7 条血泪清单」
   与 §九「REST ↔ WS 字段一致性对照表」。

### 5.3 风险

| 风险 | 影响 | 缓解 |
|---|---|---|
| 前端误以为 `list` 与 `data` 是两份独立数据，对其中一份做 `splice` 后另一份没变 | 无 —— 它们本就是同一份切片，改任一份另一份同步变 | 单测 `TestListWrap_SameBackingSlice` 锁死 |
| 后续有人把 `newXxxVO` 的三个调用点改回字面量，漏填 `List` | 前端拿 `undefined` | 单测 `*_DataListCoexist` 会在 CI 里红 |
| socket 字段漂移（有人给 `dto.PrivateMessageDto` 改名） | 聊天页静默空白 | docs/32 §十 给了复跑命令；`ws-probe-t42d.py` 打印字段清单便于比对 |
| 私信列表在大数据量下多序列化一份数组 | 响应体大小 ×2（私信列表本身不大，20 条约 8 KB → 16 KB） | 过渡期可接受；删掉 `data` 后自动消失。若前端迁移慢，可先按 `?legacy=1` 控制（**未实现，不建议** —— 增加分叉） |

### 5.4 未触碰的文件（确认遵守写入区）

本轮**只改**：
- `internal/dto/message.go`
- `internal/service/message_private_service.go`
- `internal/handler/message_handler.go`
- 新增 `internal/service/message_list_wrap_test.go`
- 新增 `docs/32-socket事件契约.md`
- 新增 `scripts/verify-t42d.py` / `scripts/ws-probe-t42d.py`
- 重生成 `docs/swagger/*`

**未动**：`internal/dto/` 其它文件、`scripts/gen-*.py`、`scripts/apifox-*`、
内容域任何文件、`go.mod` / `go.sum`、根 `openapi.json`（归 T-42a）。

**未 commit**（按任务纪律 `不要自己 commit`）。
