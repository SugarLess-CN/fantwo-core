# F-027 OAuth state 未命中被当成 Redis 故障回 503（redis: nil）

- 日期：2026-12-22
- 现象：微信网页登录回调 `POST /api/v1/user/oauth/wechat/web/callback` 返回 **HTTP 503**
- 线上日志实证：
  ```json
  {"level":"error","caller":"service/auth_service.go:844","msg":"oauth verify state failed, refuse the callback",
   "provider":"wechat","channel":"web","error":"redis: nil", ...}
  {"level":"error","caller":"middleware/logger.go:38","msg":"request","status":503,
   "method":"POST","path":"/api/v1/user/oauth/wechat/web/callback"}
  ```

## 根因

`verifyOAuthState` 用 `AuthTok.Get(ctx, key)` 取 OAuth state，并对「返回 err」一律当成
存储故障：

```go
raw, err := s.d.AuthTok.Get(ctx, key)
if err != nil {
    return "", errcode.ErrDependencyUnavailable   // 503
}
if raw == "" {
    return "", errcode.ErrOAuthStateInvalid       // 400（state 过期/已用/伪造）
}
```

但 `authtoken.redisStore.Get` 直接透传 go-redis 的返回值：
**key 不存在时 go-redis 返回 `redis.Nil`（err 非 nil）**。
于是「state 不存在」这个最常见的用户态（链接过期、已消费、伪造）走进了 503 分支，
而不是设计好的 400 `ErrOAuthStateInvalid`。

影响：所有 OAuth 渠道（微信 web / QQ web / GitHub web）的 state 过期回调都会 503，
客户端看到「服务不可用」而不是「请重新登录」。

## 修复

统一 `authtoken.Store.Get` 的空值约定 —— **无记录返回 `("", nil)`，不是 error**：

1. `internal/pkg/authtoken/authtoken.go`
   - `redisStore.Get`：`errors.Is(err, redis.Nil)` → 返回 `("", nil)`。
   - `Store` 接口补注释写明约定（无记录 vs 存储故障的区分，及为什么必须吃 `redis.Nil`）。
2. `internal/service/testhelpers_test.go`（memKV）、`internal/pkg/authtoken/authtoken_test.go`（memStore）
   - 未命中的 `Get` 改为返回 `("", nil)`（对齐约定；原先返回 `error("nil")` 掩盖了真实路径）。
   - `memKV.Exists` 改为直接查内存数据，不再依赖 `Get` 的 error 语义
     （改约定后发现它会把「未命中」误判为「存在」，导致验证码防重发恒命中）。
3. 线上已有其他 `redis.Nil` 处理正确的地方对照：`message_presence_service.go:161`
   即 `if err == redis.Nil { ... 视为不存在 }`，说明这是既有共识，只有 authtoken 漏了。

## 测试

- 新增 `TestVerifyOAuthStateMissingReturnsInvalidNot503`（memory store）：
  state 不存在必须返回 400 `ErrOAuthStateInvalid`，不得是 503。
- 新增 `TestVerifyOAuthStateStoreOutageStill503`：Redis 真故障仍返回 503（防线未放宽）。
- 新增 `TestRedisStoreGetMissingKeyReturnsEmpty`（**真实 go-redis + 本地 Redis**）：
  不存在的 key 必须返回 `("", nil)`；存在 key 正常读回。
- **反向验证**：去掉 `redis.Nil` 翻译 → 真实测试失败并输出
  `实际 err=redis: nil`，与线上日志逐字一致。

## 验证

- `go test ./... -count=1` 19 包全绿；`gofmt -l` 空；`go vet` 零输出。

## 遗留

- 这是「redis.Nil 与 error 混淆」的同类问题；全仓已核对：其余 `Redis.Get(...).Result()`
  调用点（verifycode / message presence / stats）均已按 err 分支正确处理或本就吞错，
  本次只修 authtoken 一处。唯一间接影响是测试替身的 `Exists`，已同步修正。
