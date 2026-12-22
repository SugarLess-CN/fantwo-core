# F-025 QQ 网页端与移动端分属两个应用，未取 unionid 导致同一人建两个账号

- 日期：2026-12-21
- 现象：用户反馈「QQ 的授权 id 有问题，PC 和移动端变成了两个应用，应该使用 unionid 作为唯一绑定凭证」
- 根因：
  1. QQ 互联里**网站应用**（PC 扫码）与**移动应用**（App SDK）是两个独立应用，
     同一个 QQ 号在两边换到的 `openid` **不同**，只有 `unionid` 相同。
  2. 代码里 `fetchMe(ctx, token, wantUnionID)` 的开关**两处都传了 `false`**：
     - `Exchange`（网页端，qq.go:199）：只有 token 响应**缺 openid** 时才调 me，且 `wantUnionID=false`；
     - `ValidateToken`（App 端，qq.go:231）：也传 `false`。
  3. 结果：两端都**从来没拿到过 unionid**。service 层虽已「先 unionid 后 openid」查找，
     但 unionid 恒空 → 只能按 openid 绑定 → 同一 QQ 号 PC 登录和 App 登录各建一个账号。
  4. QQ 互联后台的「unionid（getUnionId）」接口权限当时已开通（用户截图确认），是代码没去请求。

## 修复（pkg/oauthkit/qq.go）

1. `Exchange`（网页端）：
   - 原来：只有 `tok.OpenID == ""` 才调 me（`wantUnionID=false`）。
   - 现在：**即使 token 已带 openid，也补调一次 `fetchMe(..., true)`** 取 unionid；
     顺带比对 me 返回的 openid 与 token 里的是否一致（不一致 → ErrTokenMismatch）。
     补取失败时不影响本次登录（退化为按 openid 绑定）。
2. `ValidateToken`（App 端）：`fetchMe(..., true)` 请求 unionid；若上游返回 `100048`
   （应用未开通 unionid 权限）→ 降级为不带 unionid 再校验一次，保证不让登录失败。
3. `gofmt` + 补测试：
   - `TestQQAppValidateTokenOK` 断言改为必须带 `unionid=1`；
   - 新增 `TestQQValidateTokenFetchesUnionID`（App 端拿到 unionid 写回 token）；
   - 新增 `TestQQExchangeFetchesUnionIDEvenWithOpenID`（网页端 token 已带 openid 仍补取 unionid）；
   - 新增 `TestQQValidateTokenUnionIDScopeMissingFallback`（100048 降级路径）。
4. service 层无需改：`FindOrCreateByOAuth` 已是「① unionid → ② openid」，
   `ensureBinding`/`refreshBindingSnapshot` 已会在既有绑定上补写首次拿到的 unionid。

## 验证

- 反向验证：把 `Exchange` 改回 `wantUnionID=false` → `TestQQExchangeFetchesUnionIDEvenWithOpenID`
  立刻失败并打印「Exchange 应调 me 且带 unionid=1：map[access_token:[AT] fmt:[json]]」。
- `go test ./pkg/oauthkit/ -count=1` 全 PASS。
- `go test ./internal/service/ -run "TestFindOrCreate|TestOAuth"` 全 PASS
  （含既有「unionid 命中复用同一 user、PC+App 不分裂」用例）。
- 全量 `go test ./... -count=1` 19 包全绿；`gofmt -l` 空；`go vet` 零输出。

## 遗留

- 之前已产生的**重复账号不会自动合并**：早先按 openid 建的两个账号仍然存在。
  新逻辑下，下次两端登录会分别把 unionid 回填到各自绑定上；此时 unionid 查找会命中
  **先登录那一端**的账号（`FindBindingByUnionID` 取首条），另一端的旧绑定仍挂在自己账号上。
  要彻底合并需要一次数据迁移（按 unionid 归并 user_oauth_binding.user_id 并清理重复 user），
  涉及文章/评论等外键归属改绑，属独立任务，未在本轮做。
- 微信 PC（网站应用）与 App（移动应用）同理：其 `UserInfo` 已从 token 带 unionid，
  但微信 App 渠道未开通 unionid 权限时仍会退化为 openid 绑定。
