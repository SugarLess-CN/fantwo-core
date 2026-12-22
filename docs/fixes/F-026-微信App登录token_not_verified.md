# F-026 微信 App 登录 403 token_not_verified —— Exchange 未置 Verified

- 日期：2026-12-22
- 现象：App 调 `POST /api/v1/user/oauth/wechat/app/login` 传微信 SDK 拿到的 `code`，
  返回 **HTTP 403**（`auth.oauth_token_forged` / 已映射为禁止访问）。
- 线上日志实证：
  ```
  {"level":"error","caller":"service/auth_service.go:1019","msg":"oauth app userinfo failed",
   "provider":"wechat","channel":"app","class":"token_not_verified", ...}
  {"status":403,"method":"POST","path":"/api/v1/user/oauth/wechat/app/login"}
  ```

## 根因

微信 App 登录链路是 `oauthAppLoginByCode` → `p.Exchange(ctx, code)` → `p.UserInfo(ctx, tok)`：

1. `wechatProvider.Exchange` 成功拿到 access_token / openid 后，**没有设置 `tok.Verified = true`**。
2. `wechatProvider.UserInfo` 对 App 渠道有一道防伪检查：
   ```go
   if tok.Channel == ChannelApp && !tok.Verified {
       return nil, ErrTokenNotVerified
   }
   ```
   于是换票成功后紧接着的 UserInfo 必然被自己的检查拒绝 → `class=token_not_verified` → 403。

对比 QQ：`ValidateToken` 里置了 `Verified=true`，且网页端 `Exchange` 也明确
「后端用 appkey 换来的 token 视为已校验」`tok.Verified = true`。
微信这边 `Exchange` 漏了这一行 —— 而这个 token 本来就是**后端亲自**用
appid + secret + code 向微信换的，不是客户端上报，完全可信，理应视为已校验。

## 修复（pkg/oauthkit/wechat.go）

`wechatProvider.Exchange` 在成功换到 token 且 openid 非空后补上：

```go
tok.Verified = true
```

与 QQ 语义一致；UserInfo 对「客户端直接上报、未经 Exchange/ValidateToken」的
假 token 仍然拒绝（防线不动）。

## 测试

- `TestWechatExchangeSuccess` 断言更新为「Exchange 换来的 token 必须置 Verified」。
- 新增 `TestWechatAppLoginByCodeEndToEnd`：mock 微信 token/userinfo 两个端点，
  `Exchange → UserInfo` 必须通行（复现线上链路）。
- 新增 `TestWechatAppUserInfoStillRejectsUnverified`：未经 Exchange 的伪造 app token
  仍返回 `ErrTokenNotVerified`（防线未松动）。
- **反向验证**：删掉 `tok.Verified = true` →
  `TestWechatAppLoginByCodeEndToEnd` 失败并输出
  `oauthkit: wechat UserInfo: channel "app" token not verified`，与线上日志一致。

## 验证

- `go test ./pkg/oauthkit/ -run TestWechat -count=1` 全 PASS。
- 全量 `go test ./... -count=1` 19 包全绿；`gofmt -l` 空。

## 遗留

- 若 App 拿到的 code 已过期/已使用，微信会返回 40029（ErrCodeInvalid）→ 10008，
  需客户端重新拉起授权，与本次问题无关。
