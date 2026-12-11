package service

import (
	"context"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
)

// 用户推荐（T-51，2026-12-10 用户指定）。
//
// # 需求原文
//
// 「添加用户接口，未登录也可以使用，用来推荐用户，分别是最近用户，和随机用户，
// 最近用户后端限制死最多 100 个，随机用户也要限制用户刷新的次数，
// 这些频率和数量可以在后台设置。」
//
// # 三条硬约束
//
//  1. **未登录可用** —— 路由 NoAuth，actor 匿名时跳过关注关系查询。
//  2. **最近用户硬上限 100** —— 见 recentHardCap。配置只能在此之下下调，
//     管理员把 user_recommend_recent_max 配成 9999 也只返回 100。
//     这是「后端限制死」的字面落实：不给任何绕过路径（含 query 参数）。
//  3. **随机用户防刷** —— 每身份每小时 N 次，N 由后台配置。
//     未登录按 IP、登录按 user_id 计 key（见 recommendRateKey）。

// recentDefaultMax 「最近用户」的**默认条数**（配置缺省值）。
//
// 2026-12-10 用户澄清「也可以上调」——原先按「限制死 100」实现成不可突破的硬上限，
// 现改为：**100 只是默认值**，管理员可在后台上下调整。
//
// 仍保留一个**防灾上限** recentSafetyCap：那不是业务规则，而是防止误填
// （比如手滑写成 100000）把整表拉进内存。业务上限由配置说了算。
const recentDefaultMax = 100

// recentSafetyCap 防灾上限（非业务规则）。
//
// 与「限制死 100」的区别：这个值不表达产品意图，只兜住配置事故。
// 1000 条用户卡片约几百 KB 响应，仍在可接受范围；再多就该分页而不是推荐位了。
const recentSafetyCap = 1000

// 配置缺省值（DB 读不到时的兜底，与 model.DefaultConfigSeeds 保持一致）。
const (
	defaultRandomSize   = 12
	defaultRandomRate   = 30  // 次/小时
	defaultRecentRate   = 120 // 次/小时
	randomSizeHardCap   = 50  // 随机单次上限：防止配置误填 10000 拖垮 DB
	ratePerHourFallback = 60
)

// RecommendUsersInput 推荐查询入参。
type RecommendUsersInput struct {
	Actor Actor
	// Limit 客户端请求条数；0 表示用配置默认值。
	// **最终值一律被夹到硬上限内**，客户端传再大也没用。
	Limit int
	// ExcludeIDs 「换一批」时排除上一批的 ID（仅随机生效）。
	ExcludeIDs []string
	// RateKey 限流身份标识：登录=user:<id>，未登录=ip:<addr>。由 handler 构造。
	RateKey string
}

// RecentUsers 最近注册用户（未登录可用）。
//
// 返回 []*dto.UserSearchItemDto —— **不含 email/phone/wallet** 等敏感字段。
// 复用搜索卡片的 DTO 而不是 UserDto：后者面向管理端，直接公开等于泄漏全站联系方式。
func (s *UserService) RecentUsers(ctx context.Context, in RecommendUsersInput) ([]*dto.UserSearchItemDto, int64, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, 0, e
	}
	limit := s.recentLimit(in.Limit)

	// 限流：最近列表内容固定，刷了也一样，但仍要防爬虫拉全量。
	if e := s.checkRecommendRate(ctx, in.RateKey, "recent", s.recentRate()); e != nil {
		return nil, 0, e
	}

	users, err := s.d.Users.ListRecentPublic(s.d.DB, limit)
	if err != nil {
		return nil, 0, errcode.ErrInternal
	}
	total, _ := s.d.Users.CountPublic(s.d.DB)
	out := s.toSearchItems(ctx, in.Actor, users)
	return out, total, nil
}

// RandomUsers 随机推荐用户（未登录可用，**有刷新频率限制**）。
func (s *UserService) RandomUsers(ctx context.Context, in RecommendUsersInput) ([]*dto.UserSearchItemDto, int64, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, 0, e
	}
	size := s.randomSize(in.Limit)

	// 防刷是随机接口的核心诉求（用户明确要求），超限直接 429。
	if e := s.checkRecommendRate(ctx, in.RateKey, "random", s.randomRate()); e != nil {
		return nil, 0, e
	}

	users, err := s.d.Users.ListRandomPublic(s.d.DB, size, in.ExcludeIDs)
	if err != nil {
		return nil, 0, errcode.ErrInternal
	}
	total, _ := s.d.Users.CountPublic(s.d.DB)
	out := s.toSearchItems(ctx, in.Actor, users)
	return out, total, nil
}

// recentLimit 夹取最近用户条数：[1, min(配置值, 防灾上限)]。
//
// **配置可上调也可下调**（2026-12-10 用户澄清）：默认 100，管理员改成 200 就返回 200。
// 客户端 limit 只能要得更少，不能越过服务端配置 —— 否则前端传 9999 就能拉全表。
//
//	cap = 配置值(默认100) → 夹到 [1, recentSafetyCap] → 客户端 limit 若 >0 取更小者
func (s *UserService) recentLimit(requested int) int {
	cap := recentDefaultMax
	if s.d.Cfg != nil {
		if v := s.d.Cfg.GetInt(model.ConfigKeyUserRecommendRecentMax, recentDefaultMax); v > 0 {
			cap = v
		}
	}
	if cap > recentSafetyCap {
		cap = recentSafetyCap // 防灾：配置误填超大值时兜底，不是业务上限
	}
	if cap < 1 {
		cap = 1
	}
	if requested > 0 && requested < cap {
		return requested
	}
	return cap
}

// randomSize 夹取随机条数：[1, min(配置值, 50)]。
func (s *UserService) randomSize(requested int) int {
	size := defaultRandomSize
	if s.d.Cfg != nil {
		if v := s.d.Cfg.GetInt(model.ConfigKeyUserRecommendRandomSize, defaultRandomSize); v > 0 {
			size = v
		}
	}
	if size > randomSizeHardCap {
		size = randomSizeHardCap
	}
	if size < 1 {
		size = 1
	}
	if requested > 0 && requested < size {
		return requested
	}
	return size
}

func (s *UserService) randomRate() int {
	if s.d.Cfg != nil {
		if v := s.d.Cfg.GetInt(model.ConfigKeyUserRecommendRandomRate, defaultRandomRate); v > 0 {
			return v
		}
	}
	return defaultRandomRate
}

func (s *UserService) recentRate() int {
	if s.d.Cfg != nil {
		if v := s.d.Cfg.GetInt(model.ConfigKeyUserRecommendRecentRate, defaultRecentRate); v > 0 {
			return v
		}
	}
	return defaultRecentRate
}

// toSearchItems 组装公开卡片（复用搜索的字段口径与关注态填充）。
//
// 与 ListUsersForSearch 的组装逻辑一致，抽出来避免两处漂移。
func (s *UserService) toSearchItems(ctx context.Context, actor Actor, users []model.User) []*dto.UserSearchItemDto {
	out := make([]*dto.UserSearchItemDto, 0, len(users))
	if len(users) == 0 {
		return out
	}
	following := map[string]struct{}{}
	if !actor.Anonymous() {
		if ids, err := s.followingIDs(ctx, actor.UserID); err == nil {
			for _, id := range ids {
				following[id] = struct{}{}
			}
		}
	}
	for i := range users {
		u := &users[i]
		nick := strOrEmpty(u.Nickname)
		if nick == "" {
			nick = u.Username
		}
		_, isFollowed := following[u.ID]
		nickID, nickIDStr := nickIDPair(u.NickID)
		out = append(out, &dto.UserSearchItemDto{
			ID:             u.ID,
			NickID:         nickID,
			NickIDStr:      nickIDStr,
			Username:       u.Username,
			Nickname:       nick,
			Avatar:         normalizeUploadURL(s.d.Cfg, strOrEmpty(u.Avatar)),
			Description:    strOrEmpty(u.Description),
			ArticleCount:   u.ArticleCount,
			FollowerCount:  u.FollowerCount,
			FollowingCount: u.FollowingCount,
			Level:          u.Level,
			IsMember:       isMembershipActive(u),
			IsFollowed:     isFollowed,
			CreatedAt:      u.CreatedAt.Format(time.RFC3339),
		})
	}
	return out
}

// PublicSitemapUsers 供 sitemap 构建期拉取的公开用户列表（F-023，2026-12-11）。
//
// 背景：前端 `src/app/sitemap.ts` 原来调 `userControllerFindAll`（即 GET /user），
// 但那是管理端全量列表（含 email/phone/wallet），已收紧为 user:manage →
// 构建期无 cookie 必 401 → 整个 next build 挂掉。
//
// 本方法只返回 id / created_at / updated_at，且**排除封禁/注销/软删**：
// 被封禁用户的主页不该进 sitemap，否则搜索引擎会持续抓取 403 页面。
func (s *UserService) PublicSitemapUsers(ctx context.Context, page, limit int) ([]dto.UserSitemapItemDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	page, limit = normPage(page, limit)
	users, err := s.d.Users.ListPublicSitemap(s.d.DB, page, limit)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	out := make([]dto.UserSitemapItemDto, 0, len(users))
	for i := range users {
		u := &users[i]
		out = append(out, dto.UserSitemapItemDto{
			ID:        u.ID,
			CreatedAt: u.CreatedAt.Format(time.RFC3339),
			UpdatedAt: u.UpdatedAt.Format(time.RFC3339),
		})
	}
	return out, nil
}
