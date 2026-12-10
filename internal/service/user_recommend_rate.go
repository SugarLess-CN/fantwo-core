package service

import (
	"context"

	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/go-redis/redis_rate/v10"
	"github.com/redis/go-redis/v9"
)

// 推荐接口防刷（T-51，2026-12-10）。
//
// # 选型
//
// 用 **github.com/go-redis/redis_rate/v10**（BSD-2-Clause，★1058，活跃维护）。
// 项目已依赖 redis/go-redis/v9，**零新增传递依赖**。
// 否掉 tollbooth（单机内存，多实例不共享）、ulule/limiter（活跃度低）、
// throttled（自带存储抽象与既有客户端重复）—— 完整对比见 AGENTS「限流选型」。
//
// # 算法
//
// redis_rate 用 GCRA（通用信元速率算法），Redis Lua 原子执行，
// 等价于「每小时 N 次」的滑动配额，比固定窗口计数更平滑（不会在整点集中放行）。

// recommendLimiter 进程级限流器（懒初始化；rdb 为 nil 时永远返回 nil）。
var recommendLimiter *redis_rate.Limiter

// SetRecommendRateLimiter 装配期注入 Redis 客户端。
//
// **rdb=nil 时不建限流器** —— 本地开发与降级启动没有 Redis，
// 此时 checkRecommendRate 直接放行（与项目既有 nil 安全口径一致：
// 不能因为缺少可选依赖就让公开接口不可用）。
func SetRecommendRateLimiter(rdb *redis.Client) {
	if rdb == nil {
		recommendLimiter = nil
		return
	}
	recommendLimiter = redis_rate.NewLimiter(rdb)
}

// checkRecommendRate 判一次配额；超限返回 ErrTooManyRequests。
//
// kind: "recent" / "random"，两者独立计数互不影响。
// perHour <= 0 视为**不限流**（管理员把配置设 0 可临时放开）。
//
// 三种放行情形（都是有意为之，不是漏判）：
//   - 限流器未装配（无 Redis）
//   - key 为空（拿不到身份，宁可放行也不误伤）
//   - perHour <= 0（显式关闭）
//
// Redis 出错时**放行**：限流是保护措施而非业务前置条件，
// 不能因为 Redis 抖动就让推荐页整个打不开。错误只吞不报（调用方无需感知）。
func (s *UserService) checkRecommendRate(ctx context.Context, key, kind string, perHour int) *errcode.Err {
	if recommendLimiter == nil || key == "" || perHour <= 0 {
		return nil
	}
	res, err := recommendLimiter.Allow(ctx, "recommend:"+kind+":"+key, redis_rate.PerHour(perHour))
	if err != nil {
		return nil // Redis 故障 → 放行，不阻断业务
	}
	if res.Allowed == 0 {
		return errcode.ErrTooManyRequests
	}
	return nil
}

// RecommendRateKey 构造限流身份 key。
//
// 登录用户按 user_id —— 换 IP 也逃不掉配额；
// 未登录按 IP —— 同一出口 NAT 后的多个访客会共享配额，这是可接受的折中
// （给未登录用户的配额本就宽松，且没有更可靠的匿名身份）。
//
// **不用 device-id**：那是客户端自报的，随手换一个就绕过限流。
func RecommendRateKey(userID, clientIP string) string {
	if userID != "" {
		return "u:" + userID
	}
	if clientIP != "" {
		return "ip:" + clientIP
	}
	return ""
}
