package service

import (
	"testing"

	"github.com/SugarLess-CN/fantwo-core/internal/model"
)

// stubCfgReader 只实现 GetInt 的最小配置桩（其余方法由嵌入接口占位）。
type stubRecommendCfg struct {
	ConfigReader
	vals map[string]int
}

func (s stubRecommendCfg) GetInt(key string, def int) int {
	if v, ok := s.vals[key]; ok {
		return v
	}
	return def
}

func newRecommendSvc(vals map[string]int) *UserService {
	return NewUserService(&Deps{Cfg: stubRecommendCfg{vals: vals}})
}

// TestRecentLimitHardCap 锁死用户要求「最近用户后端限制死最多 100 个」。
//
// 三条绕过路径都必须被堵：
//  1. 客户端 limit 传超大值
//  2. 管理员把配置写成超大值
//  3. 两者同时超大
func TestRecentLimitHardCap(t *testing.T) {
	cases := []struct {
		name      string
		cfg       int
		requested int
		want      int
	}{
		{"默认", 0, 0, 100},
		{"客户端传 9999", 0, 9999, 100},
		{"配置写 9999", 9999, 0, 100},
		{"两者都超大", 9999, 9999, 100},
		{"配置下调到 20", 20, 0, 20},
		{"配置 20 客户端要 50 → 取配置", 20, 50, 20},
		{"配置 20 客户端要 5 → 取更小", 20, 5, 5},
		{"配置非法 0 → 用默认", 0, 0, 100},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			vals := map[string]int{}
			if c.cfg > 0 {
				vals[model.ConfigKeyUserRecommendRecentMax] = c.cfg
			}
			s := newRecommendSvc(vals)
			if got := s.recentLimit(c.requested); got != c.want {
				t.Errorf("recentLimit(%d) cfg=%d → %d, want %d", c.requested, c.cfg, got, c.want)
			}
			// 不变量：任何情况下都不得超过硬上限
			if got := s.recentLimit(c.requested); got > recentHardCap {
				t.Errorf("突破硬上限：%d > %d", got, recentHardCap)
			}
		})
	}
}

// TestRandomSizeClamp 随机条数夹取（防配置误填拖垮 DB）。
func TestRandomSizeClamp(t *testing.T) {
	s := newRecommendSvc(map[string]int{model.ConfigKeyUserRecommendRandomSize: 10000})
	if got := s.randomSize(0); got != randomSizeHardCap {
		t.Errorf("配置 10000 应被夹到 %d，实际 %d", randomSizeHardCap, got)
	}
	s2 := newRecommendSvc(map[string]int{model.ConfigKeyUserRecommendRandomSize: 8})
	if got := s2.randomSize(0); got != 8 {
		t.Errorf("配置 8 应生效，实际 %d", got)
	}
	if got := s2.randomSize(3); got != 3 {
		t.Errorf("客户端要 3 应取更小，实际 %d", got)
	}
	// 无配置时用默认
	s3 := newRecommendSvc(nil)
	if got := s3.randomSize(0); got != defaultRandomSize {
		t.Errorf("无配置应用默认 %d，实际 %d", defaultRandomSize, got)
	}
}

// TestRecommendRateKey 限流身份：登录按 user_id、游客按 IP。
//
// 关键：**不用 device-id** —— 客户端自报，换一个就绕过限流。
func TestRecommendRateKey(t *testing.T) {
	if got := RecommendRateKey("u1", "1.2.3.4"); got != "u:u1" {
		t.Errorf("登录应优先用 user_id，实际 %q", got)
	}
	if got := RecommendRateKey("", "1.2.3.4"); got != "ip:1.2.3.4" {
		t.Errorf("游客应按 IP，实际 %q", got)
	}
	if got := RecommendRateKey("", ""); got != "" {
		t.Errorf("都没有时应返回空（放行不误伤），实际 %q", got)
	}
	// 换 IP 不影响登录用户的配额
	if RecommendRateKey("u1", "1.1.1.1") != RecommendRateKey("u1", "9.9.9.9") {
		t.Error("登录用户换 IP 后 key 变了 —— 可绕过限流")
	}
}

// TestCheckRecommendRateNilSafe 无 Redis / 空 key / 关闭限流时必须放行。
//
// 这是 nil 安全口径：不能因为缺少可选依赖就让公开接口不可用。
func TestCheckRecommendRateNilSafe(t *testing.T) {
	s := newRecommendSvc(nil)
	SetRecommendRateLimiter(nil) // 显式置空
	if e := s.checkRecommendRate(nil, "u:1", "random", 30); e != nil {
		t.Errorf("无限流器应放行，实际 %v", e)
	}
	if e := s.checkRecommendRate(nil, "", "random", 30); e != nil {
		t.Errorf("空 key 应放行，实际 %v", e)
	}
	if e := s.checkRecommendRate(nil, "u:1", "random", 0); e != nil {
		t.Errorf("perHour=0 表示关闭限流，应放行，实际 %v", e)
	}
}
