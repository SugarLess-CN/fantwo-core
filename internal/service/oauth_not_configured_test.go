package service

// 微信网页登录「配置缺项被压成登录失败」的回归测试（2026-12-18）。
//
// 线上现象：GET /user/oauth/wechat/web/url 返回
// {"status_code":10008,"message":"auth.oauth_failed"}，
// 日志里才有 class=not_configured —— 而真正的缺项是 wechat_web_redirect_uri 为空。
//
// 两处原因叠加：
//  1. 配置本身缺 wechat_web_redirect_uri（运维侧补齐即可）；
//  2. oauthAuthURL 把 AuthURL 返回的 ErrNotConfigured 压成了泛化的 oauthFailed，
//     前端与运维都看不出是「没配」而不是「登录失败」。
//
// 这里锁的是第 2 点：未配置必须返回专用的 20026（auth.oauth_not_configured）。

import (
	"context"
	"testing"

	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/pkg/oauthkit"
	"go.uber.org/zap"
)

// stubOAuthCfg 只实现 ConfigReader，按 map 返回配置值（未命中返回默认值）。
type stubOAuthCfg struct {
	vals map[string]string
}

func (s stubOAuthCfg) GetString(key, def string) string {
	if v, ok := s.vals[key]; ok {
		return v
	}
	return def
}
func (s stubOAuthCfg) GetBool(key string, def bool) bool { return def }
func (s stubOAuthCfg) GetInt(key string, def int) int    { return def }

func newOAuthSvcWithCfg(vals map[string]string) *AuthService {
	d := &Deps{
		Cfg:     stubOAuthCfg{vals: vals},
		AuthTok: newMemKV(),
		Logger:  zap.NewNop(),
	}
	return NewAuthService(d)
}

const testDID = "7b1f8ff6-95c3-4894-a4fa-a7308c33ea30"

// TestWechatWebAuthURLMissingRedirectURI 缺 redirect_uri 必须返回 20026，不能是 10008。
func TestWechatWebAuthURLMissingRedirectURI(t *testing.T) {
	svc := newOAuthSvcWithCfg(map[string]string{
		oauthkit.ConfigKeyWechatWebAppID:  "wx_test_appid",
		oauthkit.ConfigKeyWechatWebSecret: "wx_test_secret",
		// 故意不给 ConfigKeyWechatWebRedirectURI
	})
	_, e := svc.oauthAuthURL(context.Background(), oauthkit.ProviderWechat, oauthkit.ChannelWeb, testDID)
	if e == nil {
		t.Fatal("缺 redirect_uri 应失败")
	}
	if e.BizCode != errcode.BizOAuthNotConfigured {
		t.Fatalf("缺 redirect_uri 应返回 20026（第三方登录未配置），实际 %d / %s", e.BizCode, e.Msg())
	}
}

// TestWechatWebAuthURLMissingAppID 缺 appid 同样应返回 20026（Provider 层已拦）。
func TestWechatWebAuthURLMissingAppID(t *testing.T) {
	svc := newOAuthSvcWithCfg(map[string]string{
		oauthkit.ConfigKeyWechatWebRedirectURI: "https://www.fantwo.cc/callback",
	})
	_, e := svc.oauthAuthURL(context.Background(), oauthkit.ProviderWechat, oauthkit.ChannelWeb, testDID)
	if e == nil || e.BizCode != errcode.BizOAuthNotConfigured {
		t.Fatalf("缺 appid 应返回 20026，实际 %v", e)
	}
}

// TestWechatWebAuthURLConfigured 三项齐全必须生成可用的授权链接。
//
// 同时锁住微信的硬性格式：redirect_uri 必须 urlEncode，链接末尾带 #wechat_redirect。
func TestWechatWebAuthURLConfigured(t *testing.T) {
	redirect := "https://www.fantwo.cc/callback"
	svc := newOAuthSvcWithCfg(map[string]string{
		oauthkit.ConfigKeyWechatWebAppID:       "wx546665b783674034",
		oauthkit.ConfigKeyWechatWebSecret:      "wx_test_secret",
		oauthkit.ConfigKeyWechatWebRedirectURI: redirect,
	})
	out, e := svc.oauthAuthURL(context.Background(), oauthkit.ProviderWechat, oauthkit.ChannelWeb, testDID)
	if e != nil {
		t.Fatalf("配置齐全却失败: %v", e)
	}
	if out.URL == "" || out.State == "" {
		t.Fatalf("应同时返回 url 与 state: %+v", out)
	}
	for _, want := range []string{
		"appid=wx546665b783674034",
		"response_type=code",
		"scope=snsapi_login",
		"redirect_uri=https%3A%2F%2Fwww.fantwo.cc%2Fcallback",
		"#wechat_redirect",
	} {
		if !contains(out.URL, want) {
			t.Errorf("授权链接缺少 %q\n实际: %s", want, out.URL)
		}
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
