# F-023 · sitemap 构建挂掉：前端调了需鉴权的 GET /user

| 项 | 内容 |
|---|---|
| **发现时间** | 2026-12-11 |
| **报告人** | 用户（前端 `next build` 失败，定位到 `/user?page=1&limit=100` 返回 401） |
| **影响面** | 前端 `src/app/sitemap.ts` 的构建；其余三个接口（category / tag / published ids）均正常 |
| **严重级别** | P1 —— 阻断前端生产构建 |
| **根因** | 契约不匹配：前端 sitemap 沿用原 NestJS 时代的 `userControllerFindAll`（`@NoAuth` 公开列表）；Go 版把 `GET /user` 收紧为管理端（`user:manage`），构建期无 cookie → 401 → `Promise.all` 整体 reject |
| **修法** | **不放开 `GET /user`**，新增 sitemap 专用的最小公开端点 `GET /user/sitemap` |
| **状态** | ✅ 已上线验证 |

---

## 一、现象

用户报告：

> `/user?page=1&limit=100` 返回 401 `auth.need_login`，其余三个接口都返回 200。
> sitemap.ts 调用的是未鉴权的 `@/api`，构建时没有 cookie，一失败就让整个 build 挂掉。

复现（线上，匿名）：

```
GET /api/v1/user?page=1&limit=100
→ HTTP 401  {"message":"auth.need_login","status_code":20001,...}
```

## 二、根因：两侧各有理由，但契约对不上

### 2.1 前端侧

`Nodejs/picart_next/src/app/sitemap.ts:74-76`：

```ts
collectPagedItems<SitemapItem>((page, limit) =>
  userControllerFindAll({ query: { page, limit } }),
),
```

它对 users 的使用只有两处（:128-133）：

```ts
addPath(`/account/${user.id}`, { lastModified: user.updatedAt || user.createdAt })
```

**只需要 `id` + `updated_at`/`created_at` 三个字段。**

### 2.2 后端侧

`internal/router/user_routes.go`：

```go
// 全站用户列表属管理能力：收紧为 user:manage。
// 原项目此处是 @NoAuth() 公开列表（会泄露全部用户），我方按安全加固处理；
admin.GET("", canUserManage, userH.FindAll)
```

`GET /user` 返回的是管理端全量 `UserDto`（含 email / phone / wallet / roles / config）。
原 NestJS 把它 `@NoAuth` 公开是**泄漏全站用户联系方式的缺陷**，Go 版有意收紧。

### 2.3 结论

**两边都没错，错的是让 sitemap 去调管理端接口。**
正确做法是给 sitemap 一个只返回它所需最小字段的公开端点。

## 三、修复

### 3.1 新增 `GET /user/sitemap`（NoAuth）

只返回三列：

```json
{ "status_code": 0, "data": [
  { "id": "9f1d…", "created_at": "2026-12-01T10:00:00Z", "updated_at": "2026-12-10T12:00:00Z" },
  …
] }
```

| 文件 | 改动 |
|---|---|
| `internal/repository/user.go` | `ListPublicSitemap`：`SELECT id, created_at, updated_at` + `publicUserScope` + 单页上限 500 |
| `internal/dto/user.go` | `UserSitemapItemDto`（3 字段）；`UserSitemapListDto = []UserSitemapItemDto` |
| `internal/service/user_recommend.go` | `PublicSitemapUsers` |
| `internal/handler/user_recommend.go` | `SitemapUsers` + swagger 注解（`security: []`） |
| `internal/router/user_routes.go` | 挂 optAuth 组 `/user/sitemap` |
| `scripts/gen-openapi.py` | paths/ops 快照 263/337 → 264/338 |

### 3.2 两个刻意的设计决定

**① `data` 直接是数组，不包 `{list, meta}`**

前端 `collectPagedItems` 的解析路径是 `response.data?.data?.data`：
第一层是 axios 包装，第二层是本项目响应信封，第三层就是 `data`。
这套双层 data 继承自原 NestJS。若后端包成 `{list,total}`，前端会**静默拿到空数组**（不报错），
sitemap 直接少掉所有用户页。所以 DTO 定义成 `type UserSitemapListDto = []UserSitemapItemDto`，并在注释里写明原因。

前端停止翻页的条件是「本页条数 < PAGE_SIZE」，不读 total/meta，所以不需要分页元信息。

**② 排除封禁 / 注销 / 软删用户**

复用 `publicUserScope`（与用户推荐同源）。被封禁用户的主页不该进 sitemap ——
否则搜索引擎会持续抓取打不开的页面。

### 3.3 否掉的备选

| 方案 | 为什么否掉 |
|---|---|
| 把 `GET /user` 放回公开 | 重新引入原仓库的泄漏缺陷：向构建脚本与任何匿名请求者公开全站 email/phone/wallet |
| sitemap 请求带管理员 token | 构建期凭据要进 CI 环境变量，泄漏面大；且 token 会过期导致构建随机失败 |
| sitemap 捕获 401 后跳过 users | 治标。sitemap 少掉全部 `/account/{id}`，SEO 目的落空，且掩盖了契约问题 |
| 复用 `/user/recommend/recent` | 它有防刷限流（每 IP 每小时 120 次）且语义是「推荐」，拿来做全量枚举是误用；默认只给 100 条 |
| 复用 `UserSearchItemDto` | 含昵称/头像/粉丝数，sitemap 用不上，不该让爬虫顺手拿到 |

## 四、验证

### 4.1 本地真机

```
① 匿名 GET /user/sitemap?page=1&limit=100
   HTTP 200 / status 0 / data 是 list / 35 条
   字段: ['created_at', 'id', 'updated_at']
   敏感字段: 无 ✅

② 对照 GET /user  → status 20001   ← 管理端保护未松动

③ limit=99999 → 返回 35 条（单页上限 500 生效）

④ 分页：limit=10 → 页1=10 页2=10 页3=10 页4=5
   页间无重叠 ✅   合计 35 ✅   前端停止条件可正常终止 ✅

⑤ 封禁 1 人 → 34 条；复原 → 35 条

⑥ 模拟前端解析路径 response.data.data.data → list / 35 条 ✅
```

### 4.2 线上

```
GET /api/v1/user/sitemap?page=1&limit=100  (匿名)
→ HTTP 200 / status 0 / 15 条
  字段: ['created_at', 'id', 'updated_at']
  敏感字段: 无 ✅

对照 GET /api/v1/user → 20001（未松动）
```

### 4.3 质量门

```
gofmt 空 / build 无输出 / vet 零 / go test 19 包全绿
verify-t42.py  32 通过 / 0 未通过
openapi.json   264 paths / 338 ops；/user/sitemap 的 security = []
```

## 五、前端要改的一行

`src/app/sitemap.ts` 把用户那一项换成新端点：

```ts
import { userControllerSitemapUsers } from "@/api";   // 重新生成 SDK 后的名字

// …
users = collectPagedItems<SitemapItem>((page, limit) =>
  userControllerSitemapUsers({ query: { page, limit } }),
),
```

`SitemapItem` 类型已有 `id` / `createdAt` / `updatedAt`，**解析逻辑与类型都不用改**。
重新生成 `@/api`（`npm run openapi`）后即可拿到新方法。

## 六、影响与风险

### 6.1 行为变化

| 接口 | 改前 | 改后 |
|---|---|---|
| `GET /user` | 需 `user:manage` | **不变** |
| `GET /user/sitemap` | 不存在 | 公开，仅 id + 时间戳 |

无 breaking change。

### 6.2 遗留

1. **前端尚未切换**到新端点（本修复只提供后端能力，build 仍会挂直到 §五那一行改掉）。
2. **无防刷限流**：sitemap 端点公开且可枚举全部公开用户 id。
   单页上限 500 + 分页，数据只有 id 与时间戳，价值低；若被滥用可加与推荐接口同款的 redis_rate。
3. **QQ 网页登录同日排查**（非本修复范围，记录备查）：
   `100008` → appid 用了移动应用的，换网站应用 `1906546826`；
   `100010` → 回调地址与 QQ 后台登记不一致，改为 `https://www.fantwo.cc/callback`。
   现授权页正常，剩余待办是 `www.fantwo.cc/callback` 页面本身仍 404，需前端部署。
