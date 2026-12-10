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

// TestRecentLimitClamp 最近用户条数夹取。
//
// 2026-12-10 用户澄清「也可以上调」：100 是**默认值**不是硬上限，
// 管理员配 200 就返回 200。但两条边界仍在：
//  1. **客户端不能越过服务端配置**（传 9999 拉全表）
//  2. **防灾上限**兜住配置误填（非业务规则）
func TestRecentLimitClamp(t *testing.T) {
	cases := []struct {
		name      string
		cfg       int
		requested int
		want      int
	}{
		{"默认 100", 0, 0, 100},
		{"客户端传 9999 → 按默认截断", 0, 9999, 100},
		{"配置上调到 200", 200, 0, 200},
		{"配置 200 客户端要 9999 → 取配置", 200, 9999, 200},
		{"配置 200 客户端要 50 → 取更小", 200, 50, 50},
		{"配置下调到 20", 20, 0, 20},
		{"配置 20 客户端要 50 → 取配置", 20, 50, 20},
		{"配置误填 99999 → 防灾上限", 99999, 0, recentSafetyCap},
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
			// 不变量①：不得超过防灾上限
			if got := s.recentLimit(c.requested); got > recentSafetyCap {
				t.Errorf("突破防灾上限：%d > %d", got, recentSafetyCap)
			}
			// 不变量②：客户端永远不能越过服务端配置值
			if c.cfg > 0 && c.cfg <= recentSafetyCap {
				if got := s.recentLimit(c.requested); got > c.cfg {
					t.Errorf("客户端越过了服务端配置：%d > %d", got, c.cfg)
				}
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
