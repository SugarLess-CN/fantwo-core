# 修复文档索引

> 每修一个缺陷 / 契约偏差，这里加一行。命名与必写章节见 [README.md](README.md)。
>
> 最后更新：2026-11-25

| 序号 | 文件 | 问题 | 严重度 | 日期 | 状态 |
|---|---|---|---|---|---|
| F-001 | [登出 token 黑名单绕过](F-001-登出token黑名单绕过.md) | 7 个域用旧中间件 `JWTAuth` 只验签，登出后旧 token 仍可用 | **P0** | 2026-11-25 | ✅ 已修复（`27f06e8`） |
| F-002 | [PATCH /user/:id 越权写](F-002-PATCH越权写.md) | 权限点用了「改自己」的 `user:update`，任何登录用户能改任何人（含 `status`/`wallet`/`roleIds` 可自我提权） | **P0** | 2026-11-25 | ✅ 已修复（`9719919`） |
| F-003 | [Login 缺 device-id 返回错错误码](F-003-Login缺device-id返回错错误码.md) | 三项参数合并判 → 统一 10008，看不出是缺请求头；`RefreshToken` 用的却是 20016 | P1 | 2026-11-25 | ✅ 已修复（`5d9f45f`） |
| F-004 | [AuthOAuthFailed 文案带未替换的 `%s`](F-004-AuthOAuthFailed文案未替换.md) | `WithKey` 不传参 → 用户看到 `"Third-party login failed: %s"` | P1 | 2026-11-25 | ✅ 已修复 |
| F-005 | [弱密码放行](F-005-弱密码放行.md) | 注册无长度校验，3 位数字 `"123"` 可注册；原仓库 `@MinLength(6)` | P1 | 2026-11-25 | ✅ 已修复 |
| F-006 | [给不存在的文章评论建孤儿数据](F-006-评论孤儿数据.md) | `POST /comment` 传不存在的 articleId 返回 200 并落库 | P1 | 2026-11-25 | ✅ 已修复 |
| F-007 | [空值序列化规范不符](F-007-空值序列化规范不符.md) | 全站响应里 `email`/`phone` 等字符串字段输出 `null`、空数组输出 `null` | P1 | 2026-11-25 | ✅ 已修复（8 域全量 + 契约漂移清零） |
| F-008 | [OAuth state 失效与上游失败不可区分](F-008-OAuth-state失效与上游失败不可区分.md) | state 重放/伪造与上游失败都返回 `10008`，前端无法判断该做什么 | P1 | 2026-11-25 | ✅ 已修复（`20031`），同类 6 个哨兵共用 `10008` 待修 |
| F-009 | [文章搜索 relevance 失效与列表误接 ES](F-009-文章搜索relevance失效与列表误接ES.md) | `sort_by` 映射缺 `relevance` 分支（默认值落到人工排序位）→ 热度排序失效；ES 接线误命中 `/article` 列表（未上线即拦下）。顺带修 `articleRowToAPI` map key camelCase（命名检查工具盲区） | P1 | 2026-11-27 | ✅ 已修复 |
| F-010 | [装饰购买恒 10007](F-010-装饰购买恒10007.md) | `POST /decoration/purchase` 一律 500：0 元装饰被 `DeductBalance` 的 `amount<=0` 拒绝，余额不足返回普通 `error` 被 `fail()` 收敛成 `ErrInternal`。修：0 元跳过扣款 + 余额不足映射 `20019 points.insufficient` | P1 | 2026-11-28 | ✅ 已修复 |
| F-011 | [普通用户改头像 403](F-011-普通用户改头像403.md) | `PATCH /user/{id}` 被 2026-11-25「安全收紧」从 `user:update` 改到 `user:manage`，导致普通用户改自己资料 403。**原 JS 的防护在 service 层（字段白名单），不在中间件**。修：中间件恢复 `user:update` + service 补 `actor` 判断与 `selfUpdatableFields` 白名单（wallet/status/role_ids 等静默剔除） | P1 | 2026-11-28 | ✅ 已修复 |
| F-012 | [权限改为数据库实时读取](F-012-权限改为数据库实时读取.md) | 权限判定原先只比对 JWT 里的签发快照，管理员改完角色对方必须重登才生效。改为每次从数据库实时读（5 秒进程内缓存 + 变更处主动失效），JWT 只负责「你是谁」；查库失败回退 token 快照避免全站 403 | P1 | 2026-11-28 | ✅ 已重构 |
| F-013 | [上传去重串场景](F-013-上传去重串场景.md) | `/upload/file`（带水印）与 `/upload/avatar`（无水印）按 hash 单键去重，导致同一张图第二个接口复用第一个的记录 → 头像带水印；且 DB 唯一索引是单列 `(hash)`，改成复合 `(hash, scene)` 时若不删旧索引会变 500。修：去重键加 scene + 迁移显式换索引 + scene 提前归一化 | P1 | 2026-11-28 | ✅ 已修复 |
| F-014 | [转换器丢请求体](F-014-转换器丢请求体.md) | `swagger2_to_oas3` 要求 consumes 含 application/json 才出 requestBody，35 个操作没写 `@Accept json` → 请求体整个消失（旧产物 requestBody=0）；formData 从未转 multipart → 上传无法传文件；参数 type 留在顶层 + 路径参数缺失 = 非法 OAS3。修：三处根因 + 新增 `scripts/gen-openapi.py` 固化链路（requestBody 0→119、paths 248/322→260/334） | P1 | 2026-11-28 | ✅ 已修复 |
| F-015 | [后端只有原生WS而App用socket.io](F-015-后端只有原生WS而App用socket.io.md) | App 连 `/socket.io/?EIO=4`（socket.io v4），Go 侧只有原生 WebSocket，线协议不同 → 握手必 404 → 私信发不出去、会话列表恒空。修：引入 `zishang520/socket.io` v3（MIT），新增 `SIOGateway` 复用同一套 Auth/Dispatch/Presence，抽 `MsgEmitter` 让业务代码零改动，双协议推送。真 socket.io 客户端端到端 12/12。**追加**：接 Redis adapter 支持多实例（rdb=nil 退化为单实例），并修 adapter 默认 msgpack 导致跨实例载荷变 PascalCase 的坑 | P0 | 2026-12-02 | ✅ 已修复 |
| F-016 | [作者 is_followed 恒为 false](F-016-作者关注态恒为false.md) | `AuthorBrief.IsFollowed` 只有声明、全仓零赋值 → 关注后内容流 `author.is_followed` 恒 false。新增 `UserRepo.FollowingSet` 批量查询 + `ResolveAuthors` 加 `viewerID` 参数。7 场景真机验证 | 2026-12-02 |
| F-017 | [合集内文章列表恒 500](F-017-合集内文章列表恒500.md) | `CollectionService.buildArticleViewsFor` 手工造 `&ArticleService{repo,log}` 只赋 2 个依赖，而 `BuildViews` 访问 `s.tags`/`s.cats` 无判空 → nil receiver panic（栈顶 `CategoryRepository.FindByIDs(0x0,...)`）。改为复用装配好的 articleSvc（指针共享，thumbs/cfg 自动生效）+ BuildViews 两处判空 + actor 透传（修合集内 is_liked 恒 false）。线上实测 200，分类/封面/缩略图/访客态全部正常 | 2026-12-04 |
| F-018 | [关注标签 500](F-018-关注标签500.md) | 软删表（tag_follows/comment_likes/article_favorites/article_dislikes）的唯一索引不含 deleted_at → 取消后再操作时软删旧行仍占唯一键 → SQLSTATE 23505 → 500，且列表显示未关注形成死循环。原仓库是硬删故无此问题。改为部分唯一索引 `WHERE deleted_at = 0` + 复活旧行避免墓碑膨胀。本地与线上各三轮循环全通 | 2026-12-04 |
| F-019 | [浏览历史恒空](F-019-浏览历史恒空.md) | 只有 `POST /article/{id}/browse/progress` 会写 browse_histories，前端读详情不调它 → 表恒空。原仓库 findOne 里登录用户看详情即自动 recordBrowseHistory，迁移时漏了。FindOne 补 recordBrowse（不动 views 避免翻倍、判匿名、失败只记日志）；顺带把 browse_histories 纳入 F-018 的部分索引清单 + RestoreBrowse。线上看 2 次 → 历史 1 条 view_count=2 | 2026-12-04 |
| F-020 | [我的评论内嵌文章图片只有原图](F-020-我的评论内嵌文章图片只有原图.md) | `GET /comment/user/{id}` 的 `comment.article.images` 三档缩略图恒空（前端只剩原图可用）。主因 **UserComments 组装完直接 return，漏调 attachImages**（其他 4 个出口都调了）；另修 attachImages 不处理内嵌 article、正文插缩略图变体（xxx-small.jpg）与 uploads.path 存原图不匹配（Batch 加变体回退，只补尺寸不动 origin）、isExternalURL 支持传 cfg 避免本站图误判外链。线上四张图三档全齐 | 2026-12-09 |
| F-021 | [转换器丢弃 @Description](F-021-转换器丢弃Description.md) | `swagger2_to_oas3` 构造 nop 时只搬 summary/operationId/tags/responses，**漏了 description** → 全站 22 个操作的说明在 openapi.json / exports / Apifox **恒为空**（swag 源里有）。`enhance_op` 的 setdefault 补的是空串救不回来。顺带补 deprecated 搬运。借本次把「水印默认满屏、不打/边角需显式设置」写进 DTO+配置键+5 个 handler，并查清 **S3 直传路径不加水印**。新增 3 条断言（32/0）含反向验证。⚠️ Apifox 侧受铁律②限制需界面删条目重导 | 2026-12-10 |
| F-022 | [合集查询按访客而非作者](F-022-合集查询按访客而非作者.md) | **架构语义错误**：`/collection/article/{id}/info` 与 `/check/{id}` 查的是 `UserCollectionsContaining(actor.UserID)`（访客自己的合集），但**合集是作者对作品的编排**，点赞收藏才是浏览者的。后果：游客401（文章详情页因此挂）、登录非作者恒空。修：新增 AuthorCollectionsContaining（双重校验 collections.user_id + items.user_id 都=作者）+ 去匿名拦截 + 路由拆公开只读组（写操作仍鉴权）。T-47 内嵌字段一直是对的，属实现漂移；原仓库同样错，不照抄 | 2026-12-10 |
| F-023 | [sitemap 调了需鉴权的用户列表](F-023-sitemap调了需鉴权的用户列表.md) | 前端 `sitemap.ts` 沿用原 NestJS 的 `userControllerFindAll`（原 `@NoAuth` 公开全量用户列表），Go 版已把 `GET /user` 收紧为管理端（`user:manage`，含 email/phone/wallet）→ 构建期无 cookie 401 → `Promise.all` 整体 reject，`next build` 挂掉。**不放开 `GET /user`**（那是泄漏缺陷），新增最小公开端点 `GET /user/sitemap` 只返回 id + created_at + updated_at，`data` 直接是数组以匹配前端 `response.data.data.data` 解析路径，排除封禁/注销，单页上限 500。否掉带 token 构建、捕获 401 跳过、复用推荐接口 | 2026-12-11 |
| F-024 | [微信网页登录未配置被吞成 10008](F-024-微信网页登录未配置被吞成10008.md) | 微信 /user/oauth/wechat/web/url 返回 10008 oauth_failed。根因两层：线上 wechat_web_redirect_uri 为空（SDK 要求必填，返回 ErrNotConfigured）；而 oauthAuthURL 在 AuthURL 失败时只透传了 BizInvalidParam，把 ErrNotConfigured 压成了泛化的 oauthFailed。修：透传 20026 auth.oauth_not_configured + 线上配置补齐 + 3 个回归测试（含反向验证复现 10008）。平台侧遗留：微信仍报 redirect_uri 参数错误（需把域名加进开放平台授权回调域）；QQ 对所有候选地址报 100010（需确认后台登记地址） | 2026-12-18 |
| F-025 | [QQ 跨端 unionid 绑定](F-025-QQ跨端unionid绑定.md) | QQ 网页端与移动端是两个应用、openid 不同只有 unionid 相同。`fetchMe(..., wantUnionID)` 两处都传 false（Exchange 只在缺 openid 时调 me），两端从没拿到 unionid → 只能按 openid 绑定 → 同一 QQ 号 PC 与 App 各建一个账号。修：网页端即使 token 已带 openid 也补调 me 取 unionid；App 端 ValidateToken 也请求 unionid，遇 100048 降级。含反向验证。遗留：历史重复账号未自动合并 | 2026-12-21 |
| F-026 | [微信 App 登录 token_not_verified](F-026-微信App登录token_not_verified.md) | App 调 `POST /user/oauth/wechat/app/login` 返回 403。链路 `oauthAppLoginByCode → Exchange → UserInfo`：`wechatProvider.Exchange` 成功换票后**没置 `tok.Verified=true`**，紧接着 `UserInfo` 对 app 渠道的防伪检查 `tok.Channel==app && !tok.Verified` 直接返回 ErrTokenNotVerified（日志 class=token_not_verified）。token 本是后端用 appid+secret+code 亲自换的、来源可信，与 QQ 一致应视为已校验。修：Exchange 成功后置 Verified；新增端到端用例 + 未验证伪造 token 仍被拒 + 反向验证复现线上报错 | 2026-12-22 |
| F-027 | [OAuth state 未命中误报 503](F-027-OAuth-state未命中误报503.md) | 微信网页回调 503，日志 `redis: nil`。`verifyOAuthState` 把 `AuthTok.Get` 返回的 err 一律当存储故障→503；但 go-redis 对不存在的 key 返回 `redis.Nil`（err 非 nil），于是「state 过期/已用/伪造」这种常见态走进 503 而不是 400 ErrOAuthStateInvalid。修：`redisStore.Get` 把 `redis.Nil` 归一为 ("", nil)，补 Store 约定注释；两个测试替身对齐约定（memKV.Exists 改直接查数据，否则验证码防重发恒命中）。新增 3 用例（真实 Redis 验证翻译、缺失 state→400、Redis 真故障仍 503），反向验证复现 `err=redis: nil` | 2026-12-22 |
| F-028 | [删号后重新登录 404（孤儿 OAuth 绑定）](F-028-删号后重新登录404孤儿绑定.md) | 删号后用同一 QQ 重新登录 404。`RemoveUser` 只软删 user 行、没动 `user_oauth_binding`（唯一索引 (provider,openid) 不含 deleted_at）；下次登录 unionid 命中指向已删用户的死绑定 → `FindUserByID` 被软删过滤 → 404 `ErrUserNotExist`，每次重试都撞同一条 → 永远登不回来。修：① 登录侧 `FindOrCreateByOAuth` 命中绑定先校验 owner 存活，已删则 `HardDeleteBinding` 清孤儿绑定并按未命中重建（救现有死绑定）；② `RemoveUser` 追加 `Unscoped().Delete(&model.UserOAuthBinding{}, "user_id = ?")` 释放第三方身份。含反向验证 | 2026-12-22 |
| F-029 | [角色读取权限细分 oneread/anyread](F-029-角色读取权限细分oneread与anyread.md) | `role:read` 语义含糊（管理端读全部 vs 普通用户读自己角色）。拆成 `role:oneread`（普通用户默认拥有，只能读自己所属角色的详情/菜单）与 `role:anyread`（管理员额外赋予，读任意角色+全部角色列表）。路由按端点分级；`GET /role/{id}`、`/role/{id}/menus` 由 handler `roleReadAllowed` 判归属（实时权限源优先）。迁移 `dropLegacyRoleReadPermission` 硬删旧 `role:read` 及其关联（Unscoped，避免软删行占唯一索引）。本地真机 7/7 | 2026-12-22 |

---

## 严重度定义

| 级别 | 含义 | 例子 |
|---|---|---|
| **P0** | 安全缺陷 / 数据错误 / 提权 / 登出失效 | 越权写、黑名单绕过 |
| **P1** | 契约不符（前端要改） / 业务逻辑错但不涉及安全 | 错误码乱、字段 null、孤儿数据 |
| **P2** | 体验瑕疵 / 一致性问题 / 有替代方案 | 响应包装风格不统一、文档缺枚举 |
| **P3** | 建议 | 哨兵值未标注、命名不统一 |

---

## 状态定义

| 状态 | 含义 |
|---|---|
| ✅ 已修复 | 代码已改 + 真机复测通过 + 质量门全绿 |
| ⚠️ 部分修复 | 主要路径已修，但同类问题在其它域仍存在（文档里列清单） |
| ⏸ 暂不修 | 有明确理由（依赖外部条件 / 改动面过大需单独排期） |
