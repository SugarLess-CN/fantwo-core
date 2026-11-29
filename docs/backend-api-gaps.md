# 接口补齐交接单（本轮核对）

> 对应仓库根目录 `openapi.json`（260 path / 334 operation / 479 schema），对照移动端当前实际调用的 69 个接口。
> 本文分四块：**① 已经确认不用后端管的**、**② 还缺什么（按影响排序）**、**③ spec 自身的结构问题**、**④ 前端兼容层与补齐顺序**，最后是客户端自己的一处待修。
> 生成客户端走 `npm run openapi`，它会先跑 `scripts/patch-openapi.mjs` 再调生成器；该脚本原本用来修 register 的重复 header，现在 spec 已修，脚本退化成空转（见四.1）。

---

## 一、已经确认、不用后端管

| 事项 | 结论 |
| --- | --- |
| 取消点赞 | `POST /article/{id}/like` 传与当前相同的 `reaction_type` 即取消，不需要单独的 DELETE 接口 |
| 点赞 / 关注的返回值 | 客户端不读，只要 HTTP 成功即可，不需要返回计数 |
| 评论点赞 | 同上，「再调一次即取消」 |
| 「不喜欢文章」 | 独立的点踩功能，不需要处理 |
| `/user/register` 重复 header | 小写 `device-id` 已删除，保留 `Device-Id`（可选）。重新生成后签名是 `(body, authorization?, deviceId?, deviceName?, deviceType?)`，没有 `deviceId2` 了 |

**注意 `device_id` 参数位置变了**：以前是 `deviceId` 排在 `authorization` 前面，现在 `authorization` 在前。客户端唯一调用点 `app/auth/index.tsx:573` 只传 body，header 由 `api/client.ts` 的默认 header 统一带，所以不受影响；但如果后端以后再调整 header 顺序，生成方法的位置参数会跟着挪。

---

## 二、还缺什么（按影响排序）

### 1. 7 个写接口没有 requestBody（影响最大）

DTO 都已经在 `components/schemas` 里，但没人引用（生成器当作不存在），生成出来的方法**根本没有 body 参数**，第一个参数是 `Authorization`。

全站一共 63 个写操作没声明 `requestBody`，大部分是不需要 body 的动作（关注、取消关注、收藏、清缓存）或后台接口（`/config`、`/role`、`/points`、`/qqbot`）。下面 7 个是 App 在用、且必须带 body 的：

| 接口 | 需要声明的 body | 客户端现在怎么发 |
| --- | --- | --- |
| `POST /article/{id}/like` | `dto.ArticleReactionRequest{reaction_type}` | 塞进生成方法最后一个 `options.data` |
| `POST /article/{id}/share` | `dto.ArticleShareRequest{channel}` | 同上（`options.data`） |
| `POST /auth/sms/send` | `dto.SmsCodeRequest{phone*, scene}` | `api/compat.ts` 的 `sendSmsCode` |
| `POST /auth/sms/login` | `dto.SmsLoginRequest{phone*, code*}` | `api/compat.ts` 的 `smsLogin` |
| `POST /user/email/verification` | `dto.EmailCodeRequest{email*, type}` | `api/compat.ts` 的 `sendVerificationCode` |
| `POST /user/password/change` | `dto.ChangePasswordRequest{old_password*, new_password*}` | `api/compat.ts` 的 `changePassword` |
| `POST /user/password/reset` | `dto.ResetPasswordRequest{email*, code*, new_password*}` | `api/compat.ts` 的 `resetPassword` |

这不只是「类型难看」：生成方法没有 body 参数，把 body 当第一个参数传，axios 会把对象 `String()` 成 `Authorization: [object Object]`，同时请求体为空。现在 7 个调用全部靠 `options.data` 绕，能跑，但任何人照签名写一次就踩。

- 前 5 个补 `requestBody` 是**向后兼容**的，body 会回到第一个参数。
- **点赞 / 分享这两个带路径参数，补完生成的签名会多一个 body 位置参数，客户端现有的 `options.data` 会把 body 再当一次 options**。这两个改之前请先通知，两边同时改。
- 点赞那条最要紧：取消表态完全依赖 body 里的 `reaction_type`，spec 不声明 body，生成方法就没法用正常参数表达「取消」。

### 2. 上传接口没有 multipart 声明

`POST /upload/file`、`POST /upload/avatar`（`POST /emoji/upload` 同理）都没有 `requestBody`，生成客户端无法传文件。

- 前端位置：`lib/uploadImage.ts:178`，手写 axios + `FormData`，`Content-Type`、超时、错误解析全自己来。
- 响应 schema 是 `data: DtoUploadDto[]`（数组），但 `example` 里 `data` 写的是**单个对象**；两条上传还共用同一个内联响应类型（生成名 `UploadControllerUploadAvatar200Response`）。

需要：

```yaml
requestBody:
  required: true
  content:
    multipart/form-data:
      schema:
        type: object
        required: [file]
        properties:
          file: { type: string, format: binary }
```

字段名固定为 `file`（客户端现在就用这个）。另外建议把两条上传的 200 响应抽成具名 schema，`data` 统一成数组。

### 3. 热词接口没有 `limit`

`GET /article/hot-search` 只返回全量热词，没有 `limit`。

- 前端位置：`app/search/index.tsx:467`，现在 `slice(0, HOT_LIMIT)` 本地截前 5 条。
- 需要：加 `limit`（`integer`，默认 10）。热词表变大后，一次拉全量纯属浪费流量。

### 4. 列表包装字段名不统一

| 结构 | 接口 |
| --- | --- |
| `{ list, meta }` | 53 个分页接口（article / comment / user / tag / search / decoration / message …） |
| `{ data, meta }` | `GET /message/private/conversations`、`GET /message/private/conversations/{user_id}/messages` |
| `{ data }`（无 meta） | `GET /message/private/blocks` |

前端只能按接口分别取值，聊天页取列表要写三层 `res.data?.data?.data`（`app/chat/[id].tsx:812`）。建议统一成 `list`。

### 5. `page` / `limit` 的类型不统一

`page` 是 `string` 的 12 个、`limit` 是 `string` 的 13 个：`/collection`、`/comment/user/{user_id}`、`/comment/{id}`、`/points/users/{user_id}/transactions`、`/search/users`、`/search/tags`、`/tag`、`/tag/followed/list`、`/message/private/conversations/{user_id}/messages`、`/qqbot/*` 等。

前端一律 `String(page)` 传，能用但每次都要记得转。建议统一 `integer`。

### 6. `sort` / `sort_by` 没有 enum

客户端在传的值，后端认不认没法确认：

| 接口 | 参数 | 客户端传值 |
| --- | --- | --- |
| `GET /article` | `sort` | `latest` / `popular` |
| `GET /search` | `sort_by` | `relevance` / `latest` / `views` / `likes` |
| `GET /comment/article/{id}` | `sort_by` | `latest` / `hot` / `oldest`（不传=全部） |
| `GET /tag` | `sort_by`、`sort_order` | `hot` / `latest`、`desc` / `asc` |
| `GET /collection` | `sort` | `latest` |

如果后端静默回退到默认排序，用户只会觉得「排序坏了」。评论排序尤其明显：切了跟没切一样。请给 enum。

### 7. `scene` / `type` 没有 enum

- `dto.SmsCodeRequest.scene`：客户端传 `login`。
- `dto.EmailCodeRequest.type`：客户端传 `verification`、`reset_password`。

这两个字段决定服务端走哪套模板和校验，写错就是「验证码发不出去且没有明确报错」。

---

## 三、spec 自身的结构问题（请后端修）

### 1. 75 组响应示例还是 camelCase

schema 已经全是 snake_case，手写的 `example` 没跟着改，出现最多的键：

`createdAt` ×69、`totalPages` ×36、`commentCount` ×23、`authorName` ×22、`userId` ×8、`refreshToken` ×5、`updatedAt` ×4、`pointsBalance` ×4

最要命的是登录：`dto.LoginResultDto` 字段是 `refresh_token`，示例里写 `refreshToken`，照着示例写客户端就拿不到刷新令牌。

### 2. 21 个接口的示例把数组写成了单个对象

schema 是 `data: T[]`，`example` 里给的是 `data: {...}`，包括客户端正在用的 `/article/hot-search`、`/upload/file`、`/upload/avatar`、`/emoji/recent/list`、`/article/published/ids`。按示例调试会直接取错层级：上传那条实际要写 `response.data.data[0]`，照示例写就是 `response.data.data.url`。

### 3. 196 个 schema 从 paths 不可达

`dto.*`、`service.*`、`internal_handler.*`、`model.*` 是四套同义 DTO（`dto.CreateCommentRequest` / `service.CreateCommentRequest` / `internal_handler.*`），只有一套被引用。生成物白膨胀，接入方也分不清该用哪个。

### 4. 有两套搜索接口

- `GET /article/search`（「文章搜索，ES 优先，回落 DB」）与 `GET /search`（「搜索文章」）
- `GET /article/hot-search` 与 `GET /search/hot`（多一个 `days` 参数）

客户端现在用 `/search` 和 `/article/hot-search`。请明确哪套是正式入口、另一套是否下线。

### 5. 登录类响应都是内联 `allOf`

`/user/login`、`/user/register`、`/auth/sms/login`、三个 OAuth 回调的 200 都是同一份内联结构（`dto.ResponseBody` + `data: dto.LoginResultDto`）。生成器给每个操作各起一个名字，于是「注册拿到的登录态」类型叫 `QqOAuthControllerWebCallback200Response` —— 内容没错，但看类型名猜不到这是什么。

建议在 `components/responses` 抽一个具名响应（`LoginResultResponse`），六个接口统一 `$ref`。这样生成出来是 `LoginResultResponse`，前端 `res.data.data` 的类型一眼能对上。

### 6. socket 事件没有定义

`lib/message-socket.ts` 的类型是按 REST 字段反推的，spec 里查不到。依赖的 key：

- 消息：`message_kind`、`is_read`、`is_recalled`、`recalled_at`、`recall_reason`、`sender_id`、`receiver_id`、`created_at`、`conversation_id`
- 会话推送：`counterpart_id`、`latest_message`、`unread_count`、`last_message_at`
- 分页：`has_more`、`next_cursor`

如果服务端下发 camelCase，聊天页会静默解析不出内容。请给一份 socket 事件定义，或明确回复「与 REST 完全一致」。

### 7. i18n 带占位符的 38 个 key 拿不到实参

`message` 只有 key，没有值。比如 `category.name_exists` 回来是「分类名已存在：%s」，前端不知道 `%s` 是什么，只能把占位符抹掉，显示成「分类名已存在」。

建议二选一：① 响应加 `message_args: []`（按顺序填）；② 明确告知哪些 key 不该直接展示，前端自己攒文案（现在已经是这么兜的）。影响最明显的是 `upload.file_too_large`（`%fMB` / `%dMB`），现在前端不用这个 key，用自己拿到的 size 和 limit 拼。

---

## 四、前端兼容层位置与补齐顺序

### 1. 兼容层（就剩这些）

| 位置 | 现在还留着什么 | 收尾动作 |
| --- | --- | --- |
| `api/compat.ts` | 7 个接口的 body 全部走 `options.data`（不走就丢请求体） | spec 补 `requestBody` 后整个文件删掉 |
| `scripts/patch-openapi.mjs` | 原为把 `/user/register` 的小写 `device-id` 改成可选；spec 已删掉那条重复 header，脚本现在只是无条件复制一份 spec | 可以删，同时把 `npm run openapi` 改成直接读 `openapi.json`（单删脚本会让生成命令找不到输入文件） |
| `app/search/index.tsx:467` | `slice(0, HOT_LIMIT)` | 改成 `limit` 传参 |
| `lib/uploadImage.ts:178` | 手写 axios + FormData | 改用 `uploadControllerUploadFile` |
| `app/chat/[id].tsx:812` | `res.data?.data?.data` | `res.data?.data?.list` |

只做减法，不涉及业务逻辑调整。

### 2. 建议补齐顺序

1. **7 个 `requestBody`**（现在全压在 `api/compat.ts` 里；点赞 / 分享改之前通知一声）
2. **上传 multipart**（不补就只能一直手写 axios）
3. **热词 `limit`**（一行的事）
4. **列表包装统一 `list`**（聊天页三层 `.data` 最容易被新人写错）
5. **`page` / `limit` 统一 `integer`**（纯清理）
6. **`sort` / `sort_by`、`scene` / `type` 的 enum**（取值现在是客户端猜的）
7. **P2 文档质量**（示例 camelCase、示例形状、不可达 schema、两套搜索、socket、i18n 实参）

---

## 五、客户端自查（不需要后端处理）

按「同一 `reaction_type` 再传一次即取消」的规则，取消表态应该调 `POST /article/{id}/like` 并带上**原来的** `reaction_type`。客户端有三处写成了调 `POST /article/{id}/dislike`（点踩），结果是用户点掉自己的赞时，服务端会多记一条「踩」：

| 文件 | 行 | 场景 |
| --- | --- | --- |
| `components/article/ArticleBottomBar.tsx` | 157 | 底部栏表态，`applyReaction` 返回 `userReaction === null` 时 |
| `components/article/ReactionsStats.tsx` | 224 | 表态统计区，点已选中的表情时 |
| `components/media/GestureImageViewer.tsx` | 894 | 大图查看器双击点赞 |

改法：记住点击前的 `userReaction`，取消时用 `reactArticle(id, before.userReaction)` 重发同一个值。
