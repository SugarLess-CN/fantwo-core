// 第三方账号绑定服务（T-37c）。
//
// 职责边界：
//   - 本文件只做「把 (provider, openid / unionid) 映射到本站 user」这件事，
//     协议交互（拼 URL / 换 token / 拉 userinfo / 校验 token）全部在
//     pkg/oauthkit，不在这里重复实现。
//   - 本文件不签发 token、不碰 Redis、不碰 gin.Context。
//
// # 硬约束来源
//
// docs/14-第三方登录调研.md §7.1.2 接线禁令清单，本文件直接相关的三条：
//
//	禁令 1：不得把 Token / User 整体打进日志（Token.Raw 含明文 token）。
//	        本文件日志只出现 provider / channel / openid 之外的**分类标签**，
//	        见 oauthErrClass。
//	禁令 2：错误信息不夹带响应体片段 —— 因此日志里不出现 err.Error()，
//	        只出现 oauthErrClass(err) 与 oauthkit 哨兵名。
//	禁令 4：Token.UnionID 空串必须先判空再查询（空串不是 NULL，
//	        在 SQL 里会互相匹配，把不同的人并成同一账号）。
//
// # 查找顺序（写错会让同一人 PC + App 变成两个账号）
//
//	① provider + unionid（unionid 非空时才查）
//	② provider + openid（**不带 channel 过滤**：微信 web 与 app 是两个 appid，
//	   同一用户两渠道 openid 不同，带 channel 会漏）
//	③ GitHub 特例：email 非空时按 email 合并已有账号（保留旧 findOrCreateGithubUser 行为）
//	④ 都未命中 → 建新 user + 建 binding
package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/pkg/oauthkit"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// i18n key（T-37c 报告已列出，待 lead 在 internal/pkg/i18n/{keys.go,en.go} 补齐后
// 把这三行替换成 i18n.AuthOAuthReauthRequired / AuthOAuthTokenForged / AuthOAuthScopeMissing）。
//
// 之所以先在这里写字面量：跨文件引用尚未存在的常量会直接编译不过，
// 而 key 的字符串形态已按 i18n 命名规范（<domain>.<subject>.<result>）预先对齐，
// lead 补齐文案后只改这三行的右值即可，业务代码零改动。
// 三个 OAuth 专属文案 key（由 lead 在 i18n 包里定义，此处只引用）。
//
// 早期为了避开与 lead 并行改 i18n 的冲突，曾写成裸字面量 —— key 一旦改名
// 就会与 i18n 表静默分叉（编译不报错，运行时 message 退化成 key 原文）。
// 现在改为引用常量，改名会在编译期暴露。
const (
	keyOAuthReauthRequired = i18n.AuthOAuthReauthRequired
	keyOAuthTokenForged    = i18n.AuthOAuthTokenForged
	keyOAuthScopeMissing   = i18n.AuthOAuthScopeMissing
)

// errOAuthNotConfigured 「第三方登录未配置」的统一出口。
//
// 语义早已通用（业务码 20026 / i18n.AuthOAuthNotConfigured），但 errcode 里的
// 变量名仍带 Github 前缀。errcode 归 lead 独占（并行冲突面），因此本文件用
// 别名承接：lead 把 errcode 里的名字改成 ErrOAuthNotConfigured 后，
// 只需把这一行改为指向新名字，service 各处引用不用动。
var errOAuthNotConfigured = errcode.ErrGithubOAuthNotConfigured

// oauthFailed 第三方登录通用失败（400 / 10008 + AuthOAuthFailed）。
//
// 用于「参数本身合法，但登录无法完成」的场景；不含任何上游响应体片段（禁令 2）。
func oauthFailed() *errcode.Err {
	return errcode.ErrInvalidParam.WithKey(i18n.AuthOAuthFailed)
}

// OAuthService 第三方账号绑定服务。
//
// data 数据访问实现（oauthDataAccess）：nil 时 accessor() 回落 oauthGormAccess，
// 生产路径零感知；测试注入内存桩后可脱离真实 DB 覆盖账号归属逻辑。
type OAuthService struct {
	d    *Deps
	data oauthDataAccess
}

// NewOAuthService 构造。
func NewOAuthService(d *Deps) *OAuthService { return &OAuthService{d: d} }

// oauthDataAccess OAuthService 对持久层的最小依赖面（T-37d 引入）。
//
// 背景：go.mod 无 sqlite / sqlmock 驱动（归 lead 独占管理），service 层测试
// 无法起内存 DB。默认实现 oauthGormAccess 直接吃 s.d.DB（生产路径行为完全不变）；
// 测试注入内存桩，覆盖 FindOrCreateByOAuth 查找顺序（禁令 4 回归防线）。
//
// 方法面 = oauth_service.go 实际触达 DB 的全部查询（grep 核对，不增不减）：
// 绑定按 unionid / openid 查、建绑定、刷快照、邮箱占用（含软删）、
// 用户按 id 查、用户名 / 昵称占用检查。
// T-37e 追加账号绑定管理三件套：按用户列绑定、按 (user, provider, channel) 查、
// Unscoped 硬删绑定。
type oauthDataAccess interface {
	// ListBindingsByUser 列出某用户的全部绑定（按创建时间升序，展示顺序稳定）。
	ListBindingsByUser(userID string) ([]*model.UserOAuthBinding, error)
	// FindUserBinding 按 (userID, provider, channel) 查该用户自己的绑定；
	// 不存在返回 (nil, nil)。
	FindUserBinding(userID, provider, channel string) (*model.UserOAuthBinding, error)
	// HardDeleteBinding Unscoped 硬删绑定（唯一索引 uk_oauth_provider_openid
	// 不含 deleted_at，软删行会挡住同一 openid 重新绑定 —— 见 Unbind 注释）。
	HardDeleteBinding(id string) error
	// FindBindingByUnionID 按 provider + unionid 查绑定；不存在返回 (nil, nil)。
	// 调用方已保证 unionID 非空（禁令 4）；实现可再挡一次空串。
	FindBindingByUnionID(provider, unionID string) (*model.UserOAuthBinding, error)
	// FindBindingByOpenID 按 provider + openid 查绑定（不带 channel，故意）；
	// 不存在返回 (nil, nil)。
	FindBindingByOpenID(provider, openID string) (*model.UserOAuthBinding, error)
	// CreateBinding 建绑定记录。
	CreateBinding(b *model.UserOAuthBinding) error
	// RefreshBindingSnapshot 刷新昵称/头像/渠道快照与首次见到的 unionid。
	RefreshBindingSnapshot(b *model.UserOAuthBinding, fields map[string]interface{}) error
	// EmailTakenIncludingDeleted email 是否被占用（含软删记录）。
	EmailTakenIncludingDeleted(email string) (bool, error)
	// FindUserByID 按 id 取用户；不存在返回 gorm.ErrRecordNotFound（保持原语义，
	// 由调用方统一转 errcode）。
	FindUserByID(id string) (*model.User, error)
	// ExistsUsername 用户名是否被占用（excludeID 预留）。
	ExistsUsername(username, excludeID string) (bool, error)
	// ExistsNickname 昵称是否被占用（excludeID 预留）。
	ExistsNickname(nickname, excludeID string) (bool, error)
	// FindUserByEmail 按 email 查用户（GitHub email 合并用）；不存在返回 not found。
	FindUserByEmail(email string) (*model.User, error)
	// UpdateUserFields 局部更新用户字段（GitHub 兼容字段用）。
	UpdateUserFields(id string, fields map[string]interface{}) error
	// FindRoleByName 按名称取角色（建号挂 user 角色用）。
	FindRoleByName(name string) (*model.Role, error)
	// CreateUser 建用户（含随机密码 bcrypt，已在 service 层完成）。
	CreateUser(u *model.User) error
	// CreateProfile 建 profile。
	CreateProfile(userID string) error
}

// oauthGormAccess 生产实现：全部走 s.d.DB / s.d.Users / s.d.Roles，
// 与改造前逐行为等价（同一条件、同一软删语义、同一 not-found 归一）。
type oauthGormAccess struct{ s *OAuthService }

func (g oauthGormAccess) FindBindingByUnionID(provider, unionID string) (*model.UserOAuthBinding, error) {
	if strings.TrimSpace(unionID) == "" {
		return nil, nil
	}
	return g.s.firstBinding("provider = ? AND unionid = ?", provider, unionID)
}

func (g oauthGormAccess) FindBindingByOpenID(provider, openID string) (*model.UserOAuthBinding, error) {
	return g.s.firstBinding("provider = ? AND openid = ?", provider, openID)
}

func (g oauthGormAccess) CreateBinding(b *model.UserOAuthBinding) error {
	return g.s.d.DB.Create(b).Error
}

func (g oauthGormAccess) ListBindingsByUser(userID string) ([]*model.UserOAuthBinding, error) {
	var list []*model.UserOAuthBinding
	err := g.s.d.DB.Where("user_id = ?", userID).Order("created_at ASC").Find(&list).Error
	return list, err
}

func (g oauthGormAccess) FindUserBinding(userID, provider, channel string) (*model.UserOAuthBinding, error) {
	var b model.UserOAuthBinding
	err := g.s.d.DB.Where("user_id = ? AND provider = ? AND channel = ?", userID, provider, channel).First(&b).Error
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &b, nil
}

// HardDeleteBinding Unscoped 硬删（绕过 gorm 软删作用域，物理 DELETE）。
func (g oauthGormAccess) HardDeleteBinding(id string) error {
	return g.s.d.DB.Unscoped().Delete(&model.UserOAuthBinding{}, "id = ?", id).Error
}

func (g oauthGormAccess) RefreshBindingSnapshot(b *model.UserOAuthBinding, fields map[string]interface{}) error {
	return g.s.d.DB.Model(&model.UserOAuthBinding{}).Where("id = ?", b.ID).Updates(fields).Error
}

func (g oauthGormAccess) EmailTakenIncludingDeleted(email string) (bool, error) {
	return g.s.emailTakenIncludingDeleted(email)
}

func (g oauthGormAccess) FindUserByID(id string) (*model.User, error) {
	return g.s.d.Users.FindByID(g.s.d.DB, id)
}

func (g oauthGormAccess) ExistsUsername(username, excludeID string) (bool, error) {
	return g.s.d.Users.ExistsUsername(g.s.d.DB, username, excludeID)
}

func (g oauthGormAccess) ExistsNickname(nickname, excludeID string) (bool, error) {
	return g.s.d.Users.ExistsNickname(g.s.d.DB, nickname, excludeID)
}

func (g oauthGormAccess) FindUserByEmail(email string) (*model.User, error) {
	return g.s.d.Users.FindByEmail(g.s.d.DB, email)
}

func (g oauthGormAccess) UpdateUserFields(id string, fields map[string]interface{}) error {
	return g.s.d.Users.UpdateFields(g.s.d.DB, id, fields)
}

func (g oauthGormAccess) FindRoleByName(name string) (*model.Role, error) {
	return g.s.d.Roles.FindByName(g.s.d.DB, name)
}

func (g oauthGormAccess) CreateUser(u *model.User) error {
	return g.s.d.Users.Create(g.s.d.DB, u)
}

func (g oauthGormAccess) CreateProfile(userID string) error {
	return g.s.d.Users.CreateProfile(g.s.d.DB, &model.UserProfile{UserID: userID})
}

// accessor 当前数据访问实现（测试可替换；生产恒为 oauthGormAccess）。
func (s *OAuthService) accessor() oauthDataAccess {
	if s.data != nil {
		return s.data
	}
	return oauthGormAccess{s: s}
}

// FindOrCreateByOAuth 按第三方身份查找或创建本站用户，并保证绑定关系落库。
//
// tok 提供渠道与 unionid（Token 里没有 Provider 字段，平台取自 u.Provider）；
// u 提供 openid / 昵称 / 头像 / email。
//
// 返回的用户由调用方继续做封禁判断与双 token 签发 —— 本函数不做登录态。
func (s *OAuthService) FindOrCreateByOAuth(ctx context.Context, tok *oauthkit.Token, u *oauthkit.User) (*model.User, *errcode.Err) {
	// ready 门只约束生产 gorm 路径（d.DB 必须在）；内存桩路径自带全部数据，
	// d.DB 为 nil 是桩测试的常态而非降级。
	if s.data == nil {
		if e := s.d.ready(); e != nil {
			return nil, e
		}
	}
	if u == nil {
		return nil, oauthFailed()
	}
	provider := strings.ToLower(strings.TrimSpace(u.Provider))
	openID := strings.TrimSpace(u.ID)
	// openid 是绑定主键，缺了就没有任何可靠身份可落库（空 ID 建号等于批量制造垃圾账号）。
	if provider == "" || openID == "" {
		return nil, oauthFailed()
	}
	channel := oauthkit.ChannelWeb
	if tok != nil {
		if c := strings.TrimSpace(tok.Channel); c != "" {
			channel = c
		}
	}
	// unionid：优先用 UserInfo 归一化后的值，退回 token 里的值。
	unionID := strings.TrimSpace(u.UnionID)
	if unionID == "" && tok != nil {
		unionID = strings.TrimSpace(tok.UnionID)
	}

	// ① unionid → ② openid → ③ GitHub email 合并。
	userID := ""
	acc := s.accessor()
	// 绑定命中后必须先确认它指向的用户还活着。
	//
	// 2026-12-22 线上：用户删号（RemoveUser 只软删了 user 行，没动 user_oauth_binding）
	// 之后用同一个 QQ 重新登录 —— unionid 命中那条**指向已删用户**的旧绑定，
	// 取出 userID 去 FindUserByID 被软删过滤掉 → 返回 404 ErrUserNotExist，
	// 并且每次重试都命中同一条死绑定 → 这个人永远登不回来了。
	//
	// 处理：孤儿绑定连同唯一的 (provider, openid) 键一起硬删（不删的话重新建号时
	// createOAuthUser 插入绑定会撞 uk_oauth_provider_openid → 500），然后
	// 按「未命中」继续走下面的 openid / 新建用户流程。
	// adopt 校验一条命中的绑定：返回它指向的 userID；若该用户已被删除则清理孤儿绑定并返回 ""。
	// 返回 err 表示查询失败（不是「已删除」），调用方要直接报错而不是删绑定。
	adopt := func(b *model.UserOAuthBinding) (string, error) {
		if b == nil {
			return "", nil
		}
		owner, err := acc.FindUserByID(b.UserID)
		if err == nil && owner != nil {
			return b.UserID, nil
		}
		if err != nil && !IsNotFound(err) {
			return "", err
		}
		// 用户已不存在（被软删）→ 这条绑定是孤儿：里面存的 (provider, openid) 唯一键
		// 会挡住重新建号时的绑定插入，必须先硬删掉。
		s.d.Logger.Warn("oauth binding points to a deleted user, drop the orphan binding and re-register",
			zap.String("provider", provider))
		if derr := acc.HardDeleteBinding(b.ID); derr != nil {
			return "", derr
		}
		return "", nil
	}
	if unionID != "" { // 禁令 4：空串一律不参与查询
		b, err := acc.FindBindingByUnionID(provider, unionID)
		if err != nil {
			s.d.Logger.Error("oauth find binding by unionid", zap.String("provider", provider), zapErr(err))
			return nil, errcode.ErrInternal
		}
		if uid, aerr := adopt(b); aerr != nil {
			s.d.Logger.Error("oauth adopt binding by unionid", zap.String("provider", provider), zapErr(aerr))
			return nil, errcode.ErrInternal
		} else {
			userID = uid
		}
	}
	if userID == "" {
		b, err := acc.FindBindingByOpenID(provider, openID)
		if err != nil {
			s.d.Logger.Error("oauth find binding by openid", zap.String("provider", provider), zapErr(err))
			return nil, errcode.ErrInternal
		}
		if uid, aerr := adopt(b); aerr != nil {
			s.d.Logger.Error("oauth adopt binding by openid", zap.String("provider", provider), zapErr(aerr))
			return nil, errcode.ErrInternal
		} else {
			userID = uid
		}
	}
	if userID == "" && provider == oauthkit.ProviderGitHub {
		if email := strings.TrimSpace(u.Email); email != "" {
			existing, err := acc.FindUserByEmail(email)
			if err == nil {
				userID = existing.ID
			} else if !IsNotFound(err) {
				s.d.Logger.Error("oauth find user by email", zapErr(err))
				return nil, errcode.ErrInternal
			}
		}
	}

	// ④ 已有归属：补绑定 + 刷新资料快照，不改 users 表业务字段（GitHub 兼容字段除外）。
	if userID != "" {
		finalID, e := s.ensureBinding(provider, channel, openID, unionID, u, userID)
		if e != nil {
			return nil, e
		}
		if provider == oauthkit.ProviderGitHub {
			s.touchGithubCompatFields(finalID, openID, u)
		}
		user, err := acc.FindUserByID(finalID)
		if IsNotFound(err) {
			return nil, errcode.ErrUserNotExist
		}
		if err != nil {
			s.d.Logger.Error("oauth find user", zapErr(err))
			return nil, errcode.ErrInternal
		}
		return user, nil
	}

	return s.createOAuthUser(provider, channel, openID, unionID, u)
}

// findBindingByUnionID 按 provider + unionid 查绑定。
//
// 调用方必须自行保证 unionID 非空（禁令 4）；这里再挡一次是为了防止
// 将来有人「顺手」在别处复用本函数并漏掉判空。
func (s *OAuthService) findBindingByUnionID(provider, unionID string) (*model.UserOAuthBinding, error) {
	if strings.TrimSpace(unionID) == "" {
		return nil, nil
	}
	return s.firstBinding("provider = ? AND unionid = ?", provider, unionID)
}

// findBindingByOpenID 按 provider + openid 查绑定。
//
// **故意不带 channel 过滤**：微信「网站应用」与「移动应用」是两个独立 appid，
// 同一用户在两渠道的 openid 不同、unionid 相同；带 channel 会让跨端登录漏查，
// 而 (provider, openid) 本身有唯一索引，字符串形态天然不跨渠道重号。
func (s *OAuthService) findBindingByOpenID(provider, openID string) (*model.UserOAuthBinding, error) {
	return s.firstBinding("provider = ? AND openid = ?", provider, openID)
}

// firstBinding 取第一条匹配绑定；不存在返回 (nil, nil)（把 gorm 的 not found 归一掉）。
func (s *OAuthService) firstBinding(cond string, args ...interface{}) (*model.UserOAuthBinding, error) {
	var b model.UserOAuthBinding
	err := s.d.DB.Where(cond, args...).First(&b).Error
	if err != nil {
		if IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return &b, nil
}

// ensureBinding 保证 (provider, openid) 这条绑定存在并指向 userID。
//
// 返回最终采用的 userID：若该 openid 已被另一个 user 绑定（数据异常 / 并发建号），
// 以既有绑定为准 —— uk_oauth_provider_openid 是硬约束，跟着唯一索引走才不会
// 让「同一次登录返回的 user 与落库的绑定」对不上。
func (s *OAuthService) ensureBinding(provider, channel, openID, unionID string, u *oauthkit.User, userID string) (string, *errcode.Err) {
	acc := s.accessor()
	if existing, err := acc.FindBindingByOpenID(provider, openID); err != nil {
		s.d.Logger.Error("oauth check binding", zap.String("provider", provider), zapErr(err))
		return "", errcode.ErrInternal
	} else if existing != nil {
		if existing.UserID != userID {
			// 不打 openid 全值（禁令 2）；user id 是本站内部标识，可打。
			s.d.Logger.Warn("oauth binding conflict: openid already bound to another user, follow existing binding",
				zap.String("provider", provider), zap.String("userId", existing.UserID))
			userID = existing.UserID
		}
		s.refreshBindingSnapshot(acc, existing, channel, unionID, u)
		return userID, nil
	}

	b := &model.UserOAuthBinding{
		UserID:    userID,
		Provider:  provider,
		Channel:   channel,
		OpenID:    openID,
		Nickname:  u.Nickname,
		AvatarURL: u.AvatarURL,
	}
	if unionID != "" {
		unionID := unionID
		b.UnionID = &unionID
	}
	if err := acc.CreateBinding(b); err != nil {
		// 并发下短窗口内可能被另一个请求抢先插入同一个 (provider, openid)：
		// 回查一次，命中即复用，不把并发登录变成 500。
		if again, ferr := acc.FindBindingByOpenID(provider, openID); ferr == nil && again != nil {
			return again.UserID, nil
		}
		s.d.Logger.Error("oauth create binding", zap.String("provider", provider), zapErr(err))
		return "", errcode.ErrInternal
	}
	return userID, nil
}

// refreshBindingSnapshot 刷新昵称/头像快照与首次见到的 unionid。
//
// 快照仅用于展示，失败不影响登录（不能因为昵称写不进去就把人挡在门外）。
func (s *OAuthService) refreshBindingSnapshot(acc oauthDataAccess, b *model.UserOAuthBinding, channel, unionID string, u *oauthkit.User) {
	fields := map[string]interface{}{
		"channel":    channel,
		"nickname":   u.Nickname,
		"avatar_url": u.AvatarURL,
	}
	// 之前没拿到 unionid（微信 web 常见），这次拿到了就补上 —— 多端打通依赖它。
	if unionID != "" && (b.UnionID == nil || *b.UnionID == "") {
		fields["unionid"] = unionID
	}
	if err := acc.RefreshBindingSnapshot(b, fields); err != nil {
		s.d.Logger.Warn("oauth refresh binding snapshot failed", zap.String("provider", b.Provider), zapErr(err))
	}
}

// createOAuthUser 建新用户 + 建绑定 + 建 profile（生产路径单事务）。
func (s *OAuthService) createOAuthUser(provider, channel, openID, unionID string, u *oauthkit.User) (*model.User, *errcode.Err) {
	acc := s.accessor()
	username, err := s.uniqueOAuthUsername(provider, openID, u.Nickname)
	if err != nil {
		s.d.Logger.Error("oauth unique username", zapErr(err))
		return nil, errcode.ErrInternal
	}
	pwd, err := hashPassword(genCode() + genCode())
	if err != nil {
		return nil, errcode.ErrInternal
	}

	user := &model.User{
		Username: username,
		// nickname 在 user 表上是 varchar(64) **且带 uniqueIndex**（model/user.go:53）。
		// 第三方昵称重名率极高（"微信用户" / "小明"），直接落库必然撞唯一索引 →
		// 建号失败把登录打成 500。故与 username 一样做唯一化 + 截断。
		Nickname: s.uniqueOAuthNickname(provider, u.Nickname),
		Password: pwd, // 随机密码：第三方登录账号不可用密码登录
		Status:   model.UserStatusActive,
	}
	// email 只有 GitHub 会返回；且必须绕过软删账号占用唯一索引的坑（见下）。
	if email := strings.TrimSpace(u.Email); email != "" {
		taken, terr := acc.EmailTakenIncludingDeleted(email)
		if terr != nil {
			s.d.Logger.Error("oauth check email", zapErr(terr))
			return nil, errcode.ErrInternal
		}
		if !taken {
			user.Email = &email
		} else {
			// 软删账号仍占着 user.email 的唯一索引，硬写会 SQLSTATE 23505 直接把登录打成 500。
			// 安全边界：只认「未被软删」的账号做合并，软删账号不复活、不接管，
			// 本条第三方账号就以无邮箱形态建号。
			s.d.Logger.Info("oauth register without email: address held by a soft-deleted account",
				zap.String("provider", provider))
		}
	}
	if avatar := strings.TrimSpace(u.AvatarURL); avatar != "" {
		user.Avatar = &avatar // user.avatar 是 text，无需截断
	}
	// GitHub 兼容字段：旧实现一直在写，保留兼容（新绑定表才是权威来源）。
	if provider == oauthkit.ProviderGitHub {
		id := openID
		user.GithubID = &id
		if nick := strings.TrimSpace(u.Nickname); nick != "" {
			truncated := truncateRunes(nick, 255) // github_username varchar(255)
			user.GithubUsername = &truncated
		}
	}
	if role, rerr := acc.FindRoleByName(model.RoleNameUser); rerr == nil {
		user.Roles = []model.Role{*role}
	}

	// 绑定表列宽：nickname varchar(255) / avatar_url varchar(512)。
	// PostgreSQL 对 varchar(n) 超长是**报错**（SQLSTATE 22001）而不是截断，
	// 微信 headimgurl 带参数时轻易破 512，故一律先截断再落库。
	binding := &model.UserOAuthBinding{
		Provider:  provider,
		Channel:   channel,
		OpenID:    openID,
		Nickname:  truncateRunes(u.Nickname, 255),
		AvatarURL: truncateRunes(u.AvatarURL, 512),
	}
	if unionID != "" {
		uid := unionID
		binding.UnionID = &uid
	}

	// 落库：生产路径走单事务（user → binding → profile 原子成功或整体回滚），
	// 桩实现（内存）逐条落，无事务语义 —— 事务边界本身不属于本服务层测试目标。
	if _, isStub := acc.(interface{ createOAuthUserTx() bool }); !isStub {
		if err := s.d.DB.Transaction(func(tx *gorm.DB) error {
			// 分配对外展示号码（10000 起自增）；失败不阻断建号，留 NULL 由迁移回填。
			if nickID, nerr := s.d.Users.NextNickID(tx); nerr == nil {
				user.NickID = &nickID
			} else {
				s.d.Logger.Warn("oauth alloc nick_id failed, leave NULL", zapErr(nerr))
			}
			if err := s.d.Users.Create(tx, user); err != nil {
				return err
			}
			binding.UserID = user.ID
			if err := tx.Create(binding).Error; err != nil {
				return err
			}
			return s.d.Users.CreateProfile(tx, &model.UserProfile{UserID: user.ID})
		}); err != nil {
			s.d.Logger.Error("oauth register", zap.String("provider", provider), zapErr(err))
			return nil, errcode.ErrInternal
		}
		return findUserOrErrByID(s.d, user.ID)
	}

	if err := acc.CreateUser(user); err != nil {
		s.d.Logger.Error("oauth register", zap.String("provider", provider), zapErr(err))
		return nil, errcode.ErrInternal
	}
	binding.UserID = user.ID
	if err := acc.CreateBinding(binding); err != nil {
		s.d.Logger.Error("oauth register binding", zap.String("provider", provider), zapErr(err))
		return nil, errcode.ErrInternal
	}
	if err := acc.CreateProfile(user.ID); err != nil {
		s.d.Logger.Error("oauth register profile", zap.String("provider", provider), zapErr(err))
		return nil, errcode.ErrInternal
	}
	user2, ferr := acc.FindUserByID(user.ID)
	if ferr != nil {
		s.d.Logger.Error("oauth register find back", zap.String("provider", provider), zapErr(ferr))
		return nil, errcode.ErrInternal
	}
	return user2, nil
}

// emailTakenIncludingDeleted email 是否被占用（**含软删记录**）。
//
// 与 UserRepo.ExistsEmail 的区别：后者走 gorm 默认软删作用域，看不见已删账号，
// 但 PostgreSQL 的 uniqueIndex 仍然包含已删行 —— 只用前者会漏判，插入时撞 23505。
func (s *OAuthService) emailTakenIncludingDeleted(email string) (bool, error) {
	var n int64
	err := s.d.DB.Unscoped().Model(&model.User{}).Where("email = ?", email).Count(&n).Error
	return n > 0, err
}

// touchGithubCompatFields 维护 user 表的 github_id / github_username（兼容旧契约）。
//
// 失败只记日志：绑定表已是权威来源，这些列是给旧接口/旧数据看的冗余信息。
func (s *OAuthService) touchGithubCompatFields(userID, githubID string, u *oauthkit.User) {
	fields := map[string]interface{}{"github_id": githubID}
	if nick := strings.TrimSpace(u.Nickname); nick != "" {
		fields["github_username"] = nick
	}
	if err := s.accessor().UpdateUserFields(userID, fields); err != nil {
		// 撞 github_id 唯一索引（脏数据）时不能让登录失败。
		s.d.Logger.Warn("oauth touch github compat fields failed", zap.String("userId", userID), zapErr(err))
	}
}

// uniqueOAuthUsername 生成未占用的用户名。
//
// base 取平台昵称并 sanitize（昵称可能含中文 / 空格 / emoji，而 username 是
// 面向登录的标识）；sanitize 后为空时回落到 "<provider>-<openid 前 8 位>"。
func (s *OAuthService) uniqueOAuthUsername(provider, openID, nickname string) (string, error) {
	base := sanitizeUsername(nickname)
	fallback := provider + "-" + shortOAuthID(openID)
	cand := base
	if cand == "" {
		cand = fallback
	}
	for i := 0; i < 5; i++ {
		dup, err := s.accessor().ExistsUsername(cand, "")
		if err != nil {
			return "", err
		}
		if !dup {
			return cand, nil
		}
		cand = fallback + "-" + genCode()[:3]
	}
	// 5 次仍冲突：交给唯一索引兜底（宁可插入失败返回 500，也不死循环）。
	return cand, nil
}

// sanitizeUsername 只保留字母 / 数字 / 下划线 / 连字符，长度截到 32。
func sanitizeUsername(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		}
		if b.Len() >= 32 {
			break
		}
	}
	return b.String()
}

// shortOAuthID 取 openid 前 8 位（仅用于生成用户名，不进日志）。
func shortOAuthID(openID string) string {
	if len(openID) > 8 {
		return openID[:8]
	}
	return openID
}

// findUserOrErrByID 取用户并转统一错误（AuthService / OAuthService 共用）。
func findUserOrErrByID(d *Deps, id string) (*model.User, *errcode.Err) {
	user, err := d.Users.FindByID(d.DB, id)
	if IsNotFound(err) {
		return nil, errcode.ErrUserNotExist
	}
	if err != nil {
		d.Logger.Error("oauth find user", zapErr(err))
		return nil, errcode.ErrInternal
	}
	return user, nil
}

// mapOAuthErr 把 oauthkit 哨兵错误映射成本项目 errcode。
//
// 映射表见任务书 T-37c §4；要点：
//   - ErrInvalidArgument = 我的错、重试无用 → 10008 参数错误（不要误判成「重新授权」）
//   - ErrTokenExpired / ErrRefreshDead → 401 + reauth 文案（引导用户重新授权）
//   - ErrTokenMismatch / ErrTokenNotVerified → 403 + forged 文案（可能是伪造，不是用户操作失误）
//   - ErrUpstream → 500，细节只进日志不进响应
func mapOAuthErr(err error) *errcode.Err {
	switch {
	case errors.Is(err, oauthkit.ErrNotConfigured):
		return errOAuthNotConfigured
	case errors.Is(err, oauthkit.ErrInvalidArgument):
		return errcode.ErrInvalidParam
	case errors.Is(err, oauthkit.ErrCodeInvalid), errors.Is(err, oauthkit.ErrCredentialBad):
		return oauthFailed()
	case errors.Is(err, oauthkit.ErrTokenExpired), errors.Is(err, oauthkit.ErrRefreshDead):
		return errcode.ErrUnauthorized.WithKey(keyOAuthReauthRequired)
	case errors.Is(err, oauthkit.ErrTokenMismatch), errors.Is(err, oauthkit.ErrTokenNotVerified):
		return errcode.ErrForbidden.WithKey(keyOAuthTokenForged)
	case errors.Is(err, oauthkit.ErrScopeMissing):
		return errcode.ErrInvalidParam.WithKey(keyOAuthScopeMissing)
	case errors.Is(err, oauthkit.ErrEmailMissing):
		// 非错误：GitHub 用户可能没邮箱 → 建号时 email 留空（由调用方容忍，见 completeOAuthLogin）。
		return oauthFailed()
	case errors.Is(err, oauthkit.ErrAuthURLUnsupported),
		errors.Is(err, oauthkit.ErrExchangeUnsupported),
		errors.Is(err, oauthkit.ErrRefreshUnsupported):
		// 渠道能力缺失属于接线错误（例如 QQ app 不该走 Exchange），不是用户能修的。
		return oauthFailed()
	default:
		// ErrUpstream 与一切未知错误：对外统一内部错误，细节进日志。
		return errcode.ErrInternal
	}
}

// tolerableOAuthErr 这些错误在登录主流程里可以降级容忍（拿不到邮箱仍可建号）。
func tolerableOAuthErr(err error) bool {
	return errors.Is(err, oauthkit.ErrEmailMissing) || errors.Is(err, oauthkit.ErrScopeMissing)
}

// oauthErrClass 把 SDK 错误归类成一个短标签，**专供日志**。
//
// 禁令 1 / 禁令 2：SDK 的错误文本可能夹带上游响应体片段（含 token 明文），
// 因此日志里不打 err.Error()，只打这个分类标签。
func oauthErrClass(err error) string {
	sentinels := []struct {
		name string
		err  error
	}{
		{"not_configured", oauthkit.ErrNotConfigured},
		{"invalid_argument", oauthkit.ErrInvalidArgument},
		{"authurl_unsupported", oauthkit.ErrAuthURLUnsupported},
		{"exchange_unsupported", oauthkit.ErrExchangeUnsupported},
		{"refresh_unsupported", oauthkit.ErrRefreshUnsupported},
		{"token_not_verified", oauthkit.ErrTokenNotVerified},
		{"token_mismatch", oauthkit.ErrTokenMismatch},
		{"code_invalid", oauthkit.ErrCodeInvalid},
		{"credential_bad", oauthkit.ErrCredentialBad},
		{"token_expired", oauthkit.ErrTokenExpired},
		{"refresh_dead", oauthkit.ErrRefreshDead},
		{"scope_missing", oauthkit.ErrScopeMissing},
		{"email_missing", oauthkit.ErrEmailMissing},
		{"upstream", oauthkit.ErrUpstream},
	}
	for _, s := range sentinels {
		if errors.Is(err, s.err) {
			return s.name
		}
	}
	return "unknown"
}

// truncateRunes 按「字符数」截断到 max 个 rune。
//
// 为什么不用 s[:max]：byte 切片切在多字节字符中间会产生非法 UTF-8，
// PostgreSQL 对非法 UTF-8 直接报错（SQLSTATE 22021）。中文昵称 3 字节/字，
// 按字节截 255 只能存 85 个汉字 —— 按 rune 截才是「人能看懂的长度」。
func truncateRunes(s string, max int) string {
	if max <= 0 || s == "" {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

// uniqueOAuthNickname 生成不撞唯一索引的昵称。
//
// user.nickname 是 varchar(64) + uniqueIndex（model/user.go:53），而第三方昵称
// 重名率极高（「微信用户」「小明」），直接落库必然撞索引 → 建号失败把登录打成 500。
//
// 策略与 uniqueOAuthUsername 同构但更宽松：昵称允许中文 / emoji / 空格，
// 只在超长时截断、在重名时追加短后缀。
//
// 刻意不做脏词过滤：内容审核是独立链路（audit 域），在登录建号路径上做过滤
// 会让「审核误判 = 用户登不进来」，且审核是异步的（当前还没有正文可审）。
func (s *OAuthService) uniqueOAuthNickname(provider, nickname string) *string {
	const colWidth = 64
	// 留 5 个字符给重名后缀（"-xxx"）。
	base := truncateRunes(strings.TrimSpace(nickname), colWidth-5)
	if base == "" {
		base = provider + "用户"
	}
	nick := base
	for i := 0; i < 5; i++ {
		dup, err := s.accessor().ExistsNickname(nick, "")
		if err != nil {
			// 查询失败不阻断建号：交给唯一索引兜底。理由：一次 DB 抖动不该让用户
			// 登不进来；若真撞索引，插入会报错并返回 500（可观测），
			// 而「静默建一个无昵称账号」是不可观测的脏数据。
			s.d.Logger.Warn("oauth nickname dup check failed, falling back to unique index",
				zap.String("provider", provider), zapErr(err))
			return &nick
		}
		if !dup {
			return &nick
		}
		suffix := genCode()[:3]
		nick = truncateRunes(base, colWidth-len(suffix)-1) + "-" + suffix
	}
	// 5 次仍冲突：交给唯一索引兜底（宁可插入失败返回 500，也不死循环）。
	return &nick
}

// ---------------------------------------------------------------------------
// 账号绑定管理（T-37e）：查绑定列表 / 解绑 / 已登录绑定新平台。
//
// 三个方法都是「当前登录用户」视角，userID 由 handler 从 JWT claims 取
// （路由挂在 authGroup，中间件保证非空）。与 FindOrCreateByOAuth 的本质区别：
// 这里**不查找 / 不建号**，只动绑定表 —— 第三方身份永远落在已登录的 user 上。
//
// 日志纪律（禁令 1 / 禁令 2）：provider / channel / userId 可打；
// openid 只打前 8 位（shortOAuthID，排错够用且不可反推完整标识）；
// unionid / Token.Raw 一律不打。
// ---------------------------------------------------------------------------

// oauthBindingView 绑定列表对外视图。
//
// PII 边界：**不含 openid / unionid**（绑定主键是第三方平台标识，属于 PII；
// 前端展示用不到它们，要排错看日志）。字段名 camelCase（AGENTS 全局决策）。
type oauthBindingView struct {
	Provider  string `json:"provider"`
	Channel   string `json:"channel"`
	Nickname  string `json:"nickname"`
	AvatarURL string `json:"avatar_url"`
	BoundAt   string `json:"bound_at"` // RFC3339，取 CreatedAt
}

// ListBindings 当前用户的全部第三方绑定。
//
// 空列表返回 `bindings: []` 而不是 null（对齐 T-34b5 的 thumbnails 契约：
// 前端 .length / .map 直接可用，不给它 null 判断的负担）。
func (s *OAuthService) ListBindings(userID string) ([]*oauthBindingView, *errcode.Err) {
	if strings.TrimSpace(userID) == "" {
		return nil, errcode.ErrUnauthorized
	}
	acc := s.accessor()
	list, err := acc.ListBindingsByUser(userID)
	if err != nil {
		s.d.Logger.Error("oauth list bindings", zap.String("userId", userID), zapErr(err))
		return nil, errcode.ErrInternal
	}
	views := make([]*oauthBindingView, 0, len(list))
	for _, b := range list {
		views = append(views, &oauthBindingView{
			Provider:  b.Provider,
			Channel:   b.Channel,
			Nickname:  b.Nickname,
			AvatarURL: b.AvatarURL,
			BoundAt:   b.CreatedAt.Format(time.RFC3339),
		})
	}
	return views, nil
}

// Unbind 解绑一个第三方绑定（硬删）。
//
// # 安全规则（lead 裁定的硬约束）
//
// 可用登录方式 = 手机号非空 OR 邮箱非空 OR 除目标绑定外还有 ≥1 条第三方绑定。
// 解绑后一种都不剩 → 403（ErrOAuthUnbindLastMethod）。
//
// **Password 不能作为判据**：第三方建号写的是随机密码
// hashPassword(genCode()+genCode())，用户并不知道它 —— 若把 Password != ""
// 当「还能密码登录」，第三方账号的这条校验恒真，防线整条失效。
//
// # 软删 vs 硬删（为什么 Unscoped）
//
// uk_oauth_provider_openid(provider, openid) 唯一索引**不含 deleted_at**：
// PostgreSQL 唯一索引作用于全表行（含已软删行），软删后同一 openid 再绑定
// 必撞 23505 —— 用户解绑后永远绑不回来，除非额外写「恢复软删记录」的复活路径。
// 绑定的生命周期应该跟随用户操作（解绑 = 关系终止），不值得为审计引入
// 一条复活分支 + 半死的索引行。审计由日志承担：provider / channel / userId /
// openid 前 8 位（不落完整 openid，禁令 1）。
func (s *OAuthService) Unbind(ctx context.Context, userID, provider, channel string) *errcode.Err {
	_ = ctx // 预留：绑定管理链路暂无异步依赖；保留形参稳定 handler→service 签名
	userID = strings.TrimSpace(userID)
	provider = strings.ToLower(strings.TrimSpace(provider))
	channel = strings.ToLower(strings.TrimSpace(channel))
	if userID == "" {
		return errcode.ErrUnauthorized
	}
	if provider == "" || channel == "" {
		return errcode.ErrInvalidParam
	}
	acc := s.accessor()

	b, err := acc.FindUserBinding(userID, provider, channel)
	if err != nil {
		s.d.Logger.Error("oauth unbind find binding",
			zap.String("userId", userID), zap.String("provider", provider),
			zap.String("channel", channel), zapErr(err))
		return errcode.ErrInternal
	}
	if b == nil {
		return errcode.ErrOAuthBindingNotFound
	}

	// 解绑安全性判定：数「除目标绑定外」还剩几种登录方式。
	// 顺序：先查其余绑定（通常更便宜），不满足再看手机 / 邮箱。
	// 判据刻意不含 Password（理由见函数注释）。
	remaining, err := s.countOtherBindings(acc, userID, provider, channel)
	if err != nil {
		s.d.Logger.Error("oauth unbind count bindings", zap.String("userId", userID), zapErr(err))
		return errcode.ErrInternal
	}
	hasOther := remaining > 0
	if !hasOther {
		user, uerr := acc.FindUserByID(userID)
		if uerr != nil {
			s.d.Logger.Error("oauth unbind find user", zap.String("userId", userID), zapErr(uerr))
			return errcode.ErrInternal
		}
		hasPhone := user.Phone != nil && strings.TrimSpace(*user.Phone) != ""
		hasEmail := user.Email != nil && strings.TrimSpace(*user.Email) != ""
		if !hasPhone && !hasEmail {
			return errcode.ErrOAuthUnbindLastMethod
		}
	}

	if err := acc.HardDeleteBinding(b.ID); err != nil {
		s.d.Logger.Error("oauth unbind delete binding",
			zap.String("userId", userID), zap.String("provider", provider),
			zap.String("channel", channel), zapErr(err))
		return errcode.ErrInternal
	}
	// 审计日志：openid 只打前 8 位（禁令 1：完整 openid 是平台内 PII）。
	s.d.Logger.Info("oauth unbind",
		zap.String("userId", userID),
		zap.String("provider", provider), zap.String("channel", channel),
		zap.String("openidPrefix", shortOAuthID(b.OpenID)))
	return nil
}

// countOtherBindings 数某用户除 (provider, channel) 之外的绑定条数。
//
// 用 ListBindingsByUser 再过滤而不是单独写 SQL：绑定数是个位数级，
// 内存过滤足够，也免得往 oauthDataAccess 再塞一个 COUNT 方法。
func (s *OAuthService) countOtherBindings(acc oauthDataAccess, userID, provider, channel string) (int, error) {
	list, err := acc.ListBindingsByUser(userID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, b := range list {
		if b.Provider == provider && b.Channel == channel {
			continue
		}
		n++
	}
	return n, nil
}

// LinkToCurrentUser 把一个第三方身份绑定到当前登录用户（不查找 / 不建号）。
//
// 与登录链路（oauthWebCallback / oauthAppLoginByCode / oauthAppLoginByToken）
// 的区别：登录是「拿第三方身份换本站账号」，这里用户已经登录，第三方身份
// 只是**新增一条绑定** —— 永远落 userID，绝不触发 createOAuthUser。
//
// 流程：
//  1. web 渠道：verifyOAuthState（fail-closed，与登录同源）→ Exchange → UserInfo
//  2. app 渠道：QQ 必须 ValidateToken（禁令 5，token 由客户端上报）；微信交 code 走 Exchange
//  3. 检查 (provider, openid) 是否已被绑定：是 → 409（ErrOAuthBindingConflict）；
//     被当前用户绑过（同 provider+channel 重复绑定）同样 409（幂等由前端保证，
//     后端拒绝重复插入，避免同一 openid 两行）
//  4. 插入绑定到当前 user
//
// 返回绑定后的完整列表（前端绑定成功后直接刷新展示，不用再发一次 GET）。
func (s *OAuthService) LinkToCurrentUser(ctx context.Context, userID string, in OAuthLinkInput) ([]*oauthBindingView, *errcode.Err) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errcode.ErrUnauthorized
	}
	in.Provider = strings.ToLower(strings.TrimSpace(in.Provider))
	in.Channel = strings.ToLower(strings.TrimSpace(in.Channel))
	if in.Provider == "" || in.Channel == "" {
		return nil, errcode.ErrInvalidParam
	}
	// 渠道合法性提前挡（oauthProvider 不支持的组合在后面也会被挡，但这里
	// 先给前端一个明确的参数错误而不是「未配置」）。
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	authSvc := &AuthService{d: s.d} // 复用 state / provider 编排（同一 Deps，无新状态）
	p, e := authSvc.oauthProvider(in.Provider, in.Channel)
	if e != nil {
		return nil, e
	}

	var (
		tok *oauthkit.Token
		u   *oauthkit.User
	)
	if in.Channel == oauthkit.ChannelApp {
		if in.Provider == oauthkit.ProviderQQ {
			// QQ app：access_token + openid 都来自客户端，必须 ValidateToken（禁令 5）。
			accessToken := strings.TrimSpace(in.AccessToken)
			openID := strings.TrimSpace(in.OpenID)
			if accessToken == "" || openID == "" {
				return nil, errcode.ErrInvalidParam
			}
			tok, err := p.ValidateToken(ctx, &oauthkit.Token{
				AccessToken: accessToken, OpenID: openID,
				Channel: in.Channel, Verified: false, // 必须由 ValidateToken 置 true
			})
			if err != nil {
				s.d.Logger.Error("oauth link validate token",
					zap.String("provider", in.Provider), zap.String("channel", in.Channel),
					zap.String("class", oauthErrClass(err)))
				return nil, mapOAuthErr(err)
			}
			u, err = p.UserInfo(ctx, tok)
			if err != nil {
				s.d.Logger.Error("oauth link userinfo",
					zap.String("provider", in.Provider), zap.String("channel", in.Channel),
					zap.String("class", oauthErrClass(err)))
				return nil, mapOAuthErr(err)
			}
		} else {
			// 微信 app：客户端 SDK 只回 code，后端自己换 token（可信，无需 ValidateToken）。
			if strings.TrimSpace(in.Code) == "" {
				return nil, errcode.ErrInvalidParam
			}
			var xerr error
			tok, xerr = p.Exchange(ctx, in.Code)
			if xerr != nil {
				s.d.Logger.Error("oauth link exchange",
					zap.String("provider", in.Provider), zap.String("channel", in.Channel),
					zap.String("class", oauthErrClass(xerr)))
				return nil, mapOAuthErr(xerr)
			}
			u, xerr = p.UserInfo(ctx, tok)
			if xerr != nil {
				s.d.Logger.Error("oauth link userinfo",
					zap.String("provider", in.Provider), zap.String("channel", in.Channel),
					zap.String("class", oauthErrClass(xerr)))
				return nil, mapOAuthErr(xerr)
			}
		}
	} else {
		// web 渠道：state 校验（fail-closed，与登录共用同一套 Redis 键与一次性消费）。
		// 绑定流程不需要 did（不签发 token），忽略返回的设备标识。
		if _, e := authSvc.verifyOAuthState(ctx, in.Provider, in.Channel, in.State); e != nil {
			return nil, e
		}
		if strings.TrimSpace(in.Code) == "" {
			return nil, errcode.ErrInvalidParam
		}
		var xerr error
		tok, xerr = p.Exchange(ctx, in.Code)
		if xerr != nil {
			s.d.Logger.Error("oauth link exchange",
				zap.String("provider", in.Provider), zap.String("channel", in.Channel),
				zap.String("class", oauthErrClass(xerr)))
			return nil, mapOAuthErr(xerr)
		}
		u, xerr = p.UserInfo(ctx, tok)
		if xerr != nil {
			s.d.Logger.Error("oauth link userinfo",
				zap.String("provider", in.Provider), zap.String("channel", in.Channel),
				zap.String("class", oauthErrClass(xerr)))
			return nil, mapOAuthErr(xerr)
		}
	}

	openID := strings.TrimSpace(u.ID)
	if openID == "" {
		return nil, oauthFailed()
	}
	// 协议之后的落库段抽成 linkBindingTo（占用检查 → 插入 → 返回列表），
	// 单测直打纯数据段，协议编排由真机验收覆盖（与登录链路同源）。
	return s.linkBindingTo(userID, in.Provider, in.Channel, u, tok)
}

// linkBindingTo LinkToCurrentUser 拿到 oauthkit.User 之后的落库段。
//
// 占用检查（provider, openid）不带 channel：openid 是渠道内标识，但
// uk_oauth_provider_openid 的唯一性在 (provider, openid) 级别 —— 同一 openid
// 被任何人绑过都不允许再插。这正是「该账号已被其他用户绑定」409 的来源。
func (s *OAuthService) linkBindingTo(userID, provider, channel string, u *oauthkit.User, tok *oauthkit.Token) ([]*oauthBindingView, *errcode.Err) {
	openID := strings.TrimSpace(u.ID)
	if openID == "" {
		return nil, oauthFailed()
	}
	unionID := strings.TrimSpace(u.UnionID)
	if unionID == "" && tok != nil {
		unionID = strings.TrimSpace(tok.UnionID)
	}

	acc := s.accessor()
	existing, err := acc.FindBindingByOpenID(provider, openID)
	if err != nil {
		s.d.Logger.Error("oauth link check binding",
			zap.String("provider", provider), zapErr(err))
		return nil, errcode.ErrInternal
	}
	if existing != nil {
		return nil, errcode.ErrOAuthBindingConflict
	}

	// 列宽对齐 createOAuthUser：varchar 超长在 PostgreSQL 是报错不是截断。
	binding := &model.UserOAuthBinding{
		UserID:    userID,
		Provider:  provider,
		Channel:   channel,
		OpenID:    openID,
		Nickname:  truncateRunes(u.Nickname, 255),
		AvatarURL: truncateRunes(u.AvatarURL, 512),
	}
	if unionID != "" {
		uid := unionID
		binding.UnionID = &uid
	}
	if err := acc.CreateBinding(binding); err != nil {
		// 并发短窗口：另一请求刚插了同一 (provider, openid)。回查区分——
		// 归属别人仍 409；归属同一 user（罕见竞态重复提交）也按冲突处理，
		// 不给前端「成功但实际没插」的假象。
		if again, ferr := acc.FindBindingByOpenID(provider, openID); ferr == nil && again != nil {
			return nil, errcode.ErrOAuthBindingConflict
		}
		s.d.Logger.Error("oauth link create binding",
			zap.String("provider", provider), zap.String("userId", userID), zapErr(err))
		return nil, errcode.ErrInternal
	}
	s.d.Logger.Info("oauth link",
		zap.String("userId", userID),
		zap.String("provider", provider), zap.String("channel", channel),
		zap.String("openidPrefix", shortOAuthID(openID)))
	return s.ListBindings(userID)
}

// OAuthLinkInput 已登录绑定新平台的入参。
//
// 两类形态二选一：
//   - web（微信/QQ/GitHub）：provider + channel + code + state
//   - QQ app：provider + channel("app") + accessToken + openId
//   - 微信 app：provider + channel("app") + code
type OAuthLinkInput struct {
	Provider    string `json:"provider"`
	Channel     string `json:"channel"`
	Code        string `json:"code"`
	State       string `json:"state"`
	AccessToken string `json:"access_token"`
	OpenID      string `json:"open_id"`
}
