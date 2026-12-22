// Package service 用户管理服务（profile / 用户 CRUD / 配置 / 会员 / 收藏）。
//
// 对齐原 user.service.ts：
//   - getProfile    手机/邮箱掩码 + isMember + 认证标识 + 自动签到；
//   - updateUser    资料字段局部更新（仅本人或管理员）；
//   - removeUser    删除用户（管理员权限点 user:delete）；
//   - getUserConfig / updateUserConfig / updateNotificationSettings；
//   - findAllUsers  分页 + keyword；
//   - checkAndUpdateMembershipStatus / batchCheckMembershipStatus；
//   - profile 域「我的收藏」= article_favorites 表（与内容域共用，见 model.ArticleFavorite）。
package service

import (
	"context"
	"strings"
	"time"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/authtoken"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/i18n"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"go.uber.org/zap"
	"gorm.io/gorm"
)

// UserService 用户管理业务。
type UserService struct {
	d *Deps
}

// NewUserService 构造。
func NewUserService(d *Deps) *UserService { return &UserService{d: d} }

// UserView 用户对外视图（camelCase，对齐原前端契约）。
// UserView 用户对外视图。
//
// **别名到 dto.UserDto**（2026-11-25 空值规范改造）：
// 结构定义统一放 `internal/dto/`，service/handler 层只引用不重新定义 ——
// 否则 dto 与 service 两处定义会漂移，swagger 与真实响应也对不上。
//
// 字段类型规则见 docs/21-JSON序列化规范.md：
// 字符串值类型（空 ""）、数组非 nil（空 []）、时间与嵌套对象 omitempty（空不传）。
type UserView = dto.UserDto

// RoleBrief 角色简述（别名到 dto.RoleBriefDto，理由同上）。
type RoleBrief = dto.RoleBriefDto

// buildUserView 组装用户视图（masked=true 时按原语义掩码手机/邮箱）。
//
// 空值转换规则见 docs/21-JSON序列化规范.md：
//   - 字符串：*string → string（nil 变 ""），对外不出现 null
//   - 时间：*time.Time → *string（nil 保持 nil，靠 omitempty 整个字段不传）
//   - 数组：Roles 显式初始化，空时序列化成 [] 而不是 null
func buildUserView(u *model.User, masked bool, isMember bool, cfg ConfigReader) *UserView {
	nickID, nickIDStr := nickIDPair(u.NickID)
	v := &UserView{
		ID:          u.ID,
		NickID:      nickID,
		NickIDStr:   nickIDStr,
		Username:    u.Username,
		Nickname:    strOrEmpty(u.Nickname),
		Avatar:      imageOf(cfg, strOrEmpty(u.Avatar)),
		Description: strOrEmpty(u.Description),
		Background:  imageOf(cfg, strOrEmpty(u.Background)),
		Address:     strOrEmpty(u.Address),
		Gender:      u.Gender,
		Status:      u.Status,
		// 时间用 RFC3339；nil 时保持 nil → omitempty 不传该字段
		BirthDate:           timePtrRFC3339(u.BirthDate),
		Email:               strOrEmpty(u.Email),
		Phone:               strOrEmpty(u.Phone),
		ArticleCount:        u.ArticleCount,
		FollowerCount:       u.FollowerCount,
		FollowingCount:      u.FollowingCount,
		Likes:               u.Likes,
		Level:               u.Level,
		Experience:          u.Experience,
		Wallet:              u.Wallet,
		Points:              u.Points,
		MembershipLevel:     u.MembershipLevel,
		MembershipLevelName: u.MembershipLevelName,
		MembershipStatus:    u.MembershipStatus,
		MembershipEndDate:   timePtrRFC3339(u.MembershipEndDate),
		MyInviteCode:        strOrEmpty(u.MyInviteCode),
		InviteEarnings:      u.InviteEarnings,
		InviteCount:         u.InviteCount,
		CreatedAt:           u.CreatedAt.Format(time.RFC3339),
		IsMember:            isMember,
	}
	if masked {
		// 掩码后是确定值；原值为 nil 时 maskPhone("") 会返回 ""，仍是字符串不是 null
		v.Phone = maskPhone(v.Phone)
		v.Email = maskEmail(v.Email)
	}
	// 数组必须显式初始化为空切片，否则 nil 会序列化成 null
	v.Roles = make([]RoleBrief, 0, len(u.Roles))
	for _, r := range u.Roles {
		dn := ""
		if r.DisplayName != nil {
			dn = *r.DisplayName
		}
		v.Roles = append(v.Roles, RoleBrief{ID: r.ID, Name: r.Name, DisplayName: dn})
	}
	return v
}

// timePtrRFC3339 时间指针 → RFC3339 字符串指针；nil 保持 nil。
//
// 为什么对外是 string 而不是 time.Time：
// dto 层的 CreatedAt 也是 string（swagger 里 format:"date-time"），保持一致。
// nil 时返回 nil，配合 `json:",omitempty"` 让字段整个不出现 —— 时间没有"空"的自然表示
// （传 "" 会让前端 new Date("") 得到 Invalid Date，比不传更糟）。
func timePtrRFC3339(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.Format(time.RFC3339)
	return &s
}

// maskPhone 138****8000。空串原样返回（避免把 nil 变成一个假号码）。
func maskPhone(p string) string {
	if len(p) < 7 {
		return p
	}
	return p[:3] + "****" + p[len(p)-4:]
}

// maskEmail a****@domain。空串原样返回。
func maskEmail(e string) string {
	if e == "" {
		return ""
	}
	at := strings.LastIndex(e, "@")
	if at <= 0 {
		return e
	}
	name, domain := e[:at], e[at+1:]
	if len(name) <= 1 {
		return name + "****@" + domain
	}
	return name[:1] + "****@" + domain
}

// isMembershipActive 会员是否有效（对齐原 checkMembershipStatus）。
func isMembershipActive(u *model.User) bool {
	if u.MembershipStatus != model.MembershipStatusActive || u.MembershipEndDate == nil {
		return false
	}
	return u.MembershipEndDate.After(time.Now())
}

// Profile 当前用户信息（含认证/会员/自动签到）。
// Profile 当前用户信息（GET /user/profile）。
//
// 返回 dto.UserProfileDto（= UserDto + certification）而不是手写 map：
// 手写 map 无法被 swag 解析（swagger 里 data 只能是空对象），也容易漏字段。
func (s *UserService) Profile(ctx context.Context, userID string) (*dto.UserProfileDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	user, err := s.d.Users.FindByID(s.d.DB, userID)
	if IsNotFound(err) {
		return nil, errcode.ErrUserNotExist
	}
	if err != nil {
		return nil, errcode.ErrInternal
	}
	base := buildUserView(user, true, isMembershipActive(user), s.d.Cfg)
	s.attachUserImages(ctx, base)
	base.Config = s.configOf(ctx, userID)
	// 自己看自己：is_followed 恒 false（不能出现「关注自己」）；装扮显示自己戴的。
	base.EquippedDecorations = s.userDecorationsOne(userID)
	out := &dto.UserProfileDto{UserDto: *base}
	if cert, err := s.d.Users.FindApprovedCert(s.d.DB, userID); err == nil {
		out.Certification = certDto(cert, s.certTypeName(cert.Type))
	}
	// 自动签到（原 getProfile 副作用）：失败不影响主流程。
	_, _ = s.Sign(ctx, userID, true)
	return out, nil
}

// UpdateProfileInput 资料更新入参（指针语义：nil 表示不改）。
type UpdateProfileInput struct {
	// NickID 对外展示号码，**字符串形态**。
	//
	// 为什么不是 int64：前端 JS 的 Number 超过 2^53-1 就丢精度，
	// `{"nick_id": 9007199254740993}` 在 JSON.parse 那一步就已经变成 ...992 了。
	// 所以入参收字符串，后端 parseNickID 再转 bigint。
	// 空串 = 不修改该字段（指针为 nil 时调用方不会进来）。
	NickID      *string `json:"nick_id"`
	Nickname    *string `json:"nickname"`
	Avatar      *string `json:"avatar"`
	Description *string `json:"description"`
	Background  *string `json:"background"`
	Address     *string `json:"address"`
	Gender      *string `json:"gender"`
	BirthDate   *string `json:"birth_date"`
	Email       *string `json:"email"`
	Phone       *string `json:"phone"`
}

// applyNickID 处理「修改 nick_id」的两个配置开关（用户 2026-11-28 指定）。
//
// 开关语义：
//
//	nick_id_allow_modify=false（默认）→ 传了 nick_id 也**静默忽略**，只能系统发号
//	nick_id_allow_modify=true:
//	    nick_id_allow_duplicate=false（默认）→ 允许改，但必须查重，撞号 → 10005 conflict
//	    nick_id_allow_duplicate=true          → 允许改，且允许重名
//
// 为什么默认两个都关：号码是对外展示标识，批量乱改会让人对不上号；
// 先关掉，等产品确认要「像微信号一样可自定义」再逐项打开，不必改代码。
//
// 返回 (value, set, err)：set=false 表示本次不写该字段（忽略或未传）。
func (s *UserService) applyNickID(in *string, excludeUserID string) (int64, bool, *errcode.Err) {
	if in == nil {
		return 0, false, nil
	}
	if !s.allowNickIDModify() {
		// 不允许修改：静默忽略，不报错 —— 前端可能整包回传 UserDto（含 nick_id），
		// 报错会让「改昵称」这种正常操作失败。
		return 0, false, nil
	}
	v, perr := parseNickID(*in)
	if perr != nil {
		return 0, false, errcode.ErrInvalidParam.WithKey(i18n.CommonBadRequest)
	}
	if v == nil {
		return 0, false, nil
	}
	if !s.allowNickIDDuplicate() {
		taken, e := s.d.Users.ExistsNickID(s.d.DB, *v, excludeUserID)
		if e != nil {
			s.d.Logger.Error("nick_id uniqueness check", zapErr(e))
			return 0, false, errcode.ErrInternal
		}
		if taken {
			return 0, false, errcode.ErrConflict.WithKey(i18n.CommonAlreadyExists)
		}
	}
	return *v, true, nil
}

// allowNickIDModify 读 nick_id_allow_modify（默认 false）。
func (s *UserService) allowNickIDModify() bool {
	if s.d.Cfg == nil {
		return false
	}
	return s.d.Cfg.GetBool(model.ConfigKeyNickIDAllowModify, false)
}

// allowNickIDDuplicate 读 nick_id_allow_duplicate（默认 false）。
func (s *UserService) allowNickIDDuplicate() bool {
	if s.d.Cfg == nil {
		return false
	}
	return s.d.Cfg.GetBool(model.ConfigKeyNickIDAllowDuplicate, false)
}

// anyFieldProvided 请求体里是否带了**任意**一个可更新字段。
//
// 用途见 UpdateProfile 里 len(fields)==0 的分支：区分「什么都没传」与
// 「传了但被策略全部忽略」—— 前者是客户端错误，后者应当是幂等成功。
func (in UpdateProfileInput) anyFieldProvided() bool {
	return in.NickID != nil || in.Nickname != nil || in.Avatar != nil ||
		in.Description != nil || in.Background != nil || in.Address != nil ||
		in.Gender != nil || in.BirthDate != nil || in.Email != nil || in.Phone != nil
}

// UpdateProfile 更新当前用户资料（仅本人，管理员改他人走 UpdateUser）。
func (s *UserService) UpdateProfile(ctx context.Context, userID string, in UpdateProfileInput) (*UserView, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	// 更新前快照：用于判定「资料是否本次补齐」（只在 不完整 → 完整 跃迁时发一次事件）。
	before, err := s.d.Users.FindPlainByID(s.d.DB, userID)
	if IsNotFound(err) {
		return nil, errcode.ErrUserNotExist
	}
	if err != nil {
		return nil, errcode.ErrInternal
	}
	wasComplete := isProfileComplete(before)
	fields := map[string]interface{}{}
	if v, ok, e := s.applyNickID(in.NickID, userID); e != nil {
		return nil, e
	} else if ok {
		fields["nick_id"] = v
	}
	if in.Nickname != nil && *in.Nickname != "" {
		fields["nickname"] = *in.Nickname
	}
	if in.Avatar != nil {
		fields["avatar"] = *in.Avatar
	}
	if in.Description != nil {
		fields["description"] = *in.Description
	}
	if in.Background != nil {
		fields["background"] = *in.Background
	}
	if in.Address != nil {
		fields["address"] = *in.Address
	}
	if in.Gender != nil && *in.Gender != "" {
		fields["gender"] = *in.Gender
	}
	if in.BirthDate != nil && *in.BirthDate != "" {
		t, err := time.Parse("2006-01-02", *in.BirthDate)
		if err != nil {
			return nil, errcode.ErrInvalidParam
		}
		fields["birth_date"] = t
	}
	if in.Email != nil && *in.Email != "" {
		dup, err := s.d.Users.ExistsEmail(s.d.DB, *in.Email, userID)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		if dup {
			return nil, errcode.ErrEmailExists
		}
		fields["email"] = *in.Email
	}
	if in.Phone != nil && *in.Phone != "" {
		dup, err := s.d.Users.ExistsPhone(s.d.DB, *in.Phone, userID)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		if dup {
			return nil, errcode.ErrPhoneExists
		}
		fields["phone"] = *in.Phone
	}
	if len(fields) == 0 {
		// 「请求里带了字段，但全部被策略忽略」不等于「参数错误」。
		//
		// 具体场景：nick_id_allow_modify=false 时前端整包回传 UserDto（含 nick_id），
		// 此时只有 nick_id 会被 applyNickID 静默忽略 → fields 为空。
		// 若仍报 10008，用户只是点了个「保存」就收到「参数错误」，毫无道理。
		//
		// 所以分两种：
		//   · 确实一个字段都没传   → 10008（客户端调用错误，保持原语义）
		//   · 传了但全被忽略       → 幂等 no-op，返回当前资料
		if !in.anyFieldProvided() {
			return nil, errcode.ErrInvalidParam
		}
	}
	if err := s.d.Users.UpdateFields(s.d.DB, userID, fields); err != nil {
		return nil, errcode.ErrInternal
	}
	user, err := s.d.Users.FindByID(s.d.DB, userID)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	// 资料由「不完整」变为「完整」→ 发布 user.profileCompleted（成就 PROFILE_COMPLETED）。
	if !wasComplete && isProfileComplete(user) {
		publishProfileCompleted(userID)
	}
	v := buildUserView(user, true, isMembershipActive(user), s.d.Cfg)
	s.attachUserImages(ctx, v)
	return v, nil
}

// UpdateContactInput 修改联系方式入参（docs/28 §二 A4）。
//
// 一次只能改一项：验证码是按 (target, scene) 签发的，一个 code 命不中两个 target。
type UpdateContactInput struct {
	Email            string `json:"email"`
	Phone            string `json:"phone"`
	VerificationCode string `json:"verification_code"`
}

// UpdateContact 修改邮箱 / 手机号（PATCH /user/profile/contact）。
//
// 改造前该端点用通用 UpdateProfileInput，注释写着「带验证码校验」，**实现里一个字都没有**
// —— 任何持 token 者可不带验证码把账号邮箱/手机号改成自己的，是账号接管面。
//
// 验证码场景必须与签发端点一致，否则验不过：
//   - 改邮箱 → scene "verification"（POST /user/email/verification 的默认 scene）
//   - 改手机 → scene "bind_phone"（POST /user/profile/phone/code 的 scene）
func (s *UserService) UpdateContact(ctx context.Context, userID string, in UpdateContactInput) (*UserView, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	// 一次改一项 + 验证码必填。两个都传时无法用一个 code 验两个目标，直接拒。
	if in.VerificationCode == "" || (in.Email == "" && in.Phone == "") ||
		(in.Email != "" && in.Phone != "") {
		return nil, errcode.ErrInvalidParam
	}
	codes := NewVerifyCodeStore(s.d.Redis)
	fields := map[string]interface{}{}
	if in.Email != "" {
		if dup, err := s.d.Users.ExistsEmail(s.d.DB, in.Email, userID); err != nil {
			return nil, errcode.ErrInternal
		} else if dup {
			return nil, errcode.ErrEmailExists
		}
		ok, err := codes.Verify(ctx, in.Email, "verification", in.VerificationCode)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		if !ok {
			return nil, errcode.ErrVerifyCodeInvalid
		}
		fields["email"] = in.Email
	}
	if in.Phone != "" {
		if dup, err := s.d.Users.ExistsPhone(s.d.DB, in.Phone, userID); err != nil {
			return nil, errcode.ErrInternal
		} else if dup {
			return nil, errcode.ErrPhoneExists
		}
		ok, err := codes.Verify(ctx, in.Phone, "bind_phone", in.VerificationCode)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		if !ok {
			return nil, errcode.ErrVerifyCodeInvalid
		}
		fields["phone"] = in.Phone
	}
	if err := s.d.Users.UpdateFields(s.d.DB, userID, fields); err != nil {
		return nil, errcode.ErrInternal
	}
	user, err := s.d.Users.FindByID(s.d.DB, userID)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	view := buildUserView(user, true, isMembershipActive(user), s.d.Cfg)
	s.attachUserImages(ctx, view)
	view.Config = s.configOf(ctx, userID)
	return view, nil
}

// BindPhoneInput 绑定手机号入参。
type BindPhoneInput struct {
	Phone string `json:"phone"`
	Code  string `json:"code"`
}

// BindPhone 绑定手机号（需短信验证码）。
func (s *UserService) BindPhone(ctx context.Context, userID string, in BindPhoneInput) *errcode.Err {
	if e := s.d.ready(); e != nil {
		return e
	}
	if in.Phone == "" || in.Code == "" {
		return errcode.ErrInvalidParam
	}
	if dup, err := s.d.Users.ExistsPhone(s.d.DB, in.Phone, userID); err != nil {
		return errcode.ErrInternal
	} else if dup {
		return errcode.ErrPhoneExists
	}
	codes := NewVerifyCodeStore(s.d.Redis)
	ok, err := codes.Verify(ctx, in.Phone, "bind_phone", in.Code)
	if err != nil {
		return errcode.ErrInternal
	}
	if !ok {
		return errcode.ErrVerifyCodeInvalid
	}
	if err := s.d.Users.UpdateFields(s.d.DB, userID, map[string]interface{}{"phone": in.Phone}); err != nil {
		return errcode.ErrInternal
	}
	return nil
}

// FindUser 用户详情（admin/他人视角按可见性返回）。
//
// 详情类接口：带上 config（docs/28 §四：列表 N 个用户各带 28 字段配置会让响应体爆炸，
// 所以只有详情填）。
func (s *UserService) FindUser(ctx context.Context, id string, actor Actor) (*dto.UserPublicDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	user, err := s.d.Users.FindByID(s.d.DB, id)
	if IsNotFound(err) {
		return nil, errcode.ErrUserNotExist
	}
	if err != nil {
		return nil, errcode.ErrInternal
	}
	view := buildUserView(user, true, isMembershipActive(user), s.d.Cfg)
	s.attachUserImages(ctx, view)
	// ⚠️ 该端点是**公开**的（OptionalAuth，对齐原 JS 的 @NoAuth）：
	//   · Wallet（真实余额）—— 只有自己看自己才给，他人一律 0；
	//   · Config —— **任何人都给，但只给公开 10 字段**（用户 2026-12-04 指定）。
	//
	// 改动前是「只有自己看自己才给完整 28 字段 config」，于是访客拿不到隐私开关，
	// 无法判断该用户的收藏/评论/合集/粉丝/关注/标签页签要不要显示。
	// 现在改为所有人可见 PublicConfig（6 个 hide_* + remark + watermark_enabled + id/user_id/updated_at），
	// **佣金比例与通知偏好一律不返回**（那是账号持有者的私有经营数据）。
	if actor.UserID == "" || actor.UserID != id {
		view.Wallet = 0
	}
	// 佩戴装扮 + 关注态：单个用户各一次查询（详情页不讲究这点开销，
	// 但复用批量装配保证两条路径的装配逻辑只有一份实现）。
	s.attachListContext(ctx, []*UserView{view}, actor)

	out := &dto.UserPublicDto{UserDto: *view}
	// 内嵌的完整 Config 必须清掉，否则与外层遮蔽字段语义重复（虽然序列化被覆盖，
	// 但留着会让后续维护者误以为完整配置也在这个响应里）。
	out.UserDto.Config = nil
	out.Config = s.publicConfigOf(ctx, id)
	return out, nil
}

// publicConfigOf 组装他人可见的配置块（10 字段，无佣金/通知）。
//
// 读不到配置时返回 nil（整个 config 字段不传）—— 与 configOf 同口径，
// 配置读取失败不该让用户详情接口整体失败。
func (s *UserService) publicConfigOf(ctx context.Context, userID string) *dto.UserPublicConfigDto {
	full := s.configOf(ctx, userID)
	if full == nil {
		return nil
	}
	return &dto.UserPublicConfigDto{
		ID:               full.ID,
		UserID:           full.UserID,
		UpdatedAt:        full.UpdatedAt,
		HideCollections:  full.HideCollections,
		HideComments:     full.HideComments,
		HideFavorites:    full.HideFavorites,
		HideFollowers:    full.HideFollowers,
		HideFollowings:   full.HideFollowings,
		HideTags:         full.HideTags,
		Remark:           full.Remark,
		WatermarkEnabled: full.WatermarkEnabled,
	}
}

// configOf 详情类响应用的配置块（失败返回 nil —— 配置读不到不该让资料接口整体失败）。
//
// 列表接口**不要调用它**：UserDto 被 GET /user、关注/粉丝列表复用，
// 每行带 28 字段配置会让响应体按 N 倍膨胀（docs/28 §四）。
func (s *UserService) configOf(ctx context.Context, userID string) *dto.UserConfigDto {
	cfg, e := s.GetConfig(ctx, userID)
	if e != nil {
		s.d.Logger.Warn("load user config for view failed user=" + userID)
		return nil
	}
	return cfg
}

// ListUsersInput 用户列表入参。
type ListUsersInput struct {
	Page    int
	Limit   int
	Keyword string
	// Actor 当前登录用户（用于标注 is_followed；匿名时一律 false）。
	Actor Actor
}

// ListUsers 用户分页列表。
func (s *UserService) ListUsers(ctx context.Context, in ListUsersInput) ([]*UserView, int64, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, 0, e
	}
	page, limit := normPage(in.Page, in.Limit)
	users, total, err := s.d.Users.List(s.d.DB, page, limit, in.Keyword)
	if err != nil {
		return nil, 0, errcode.ErrInternal
	}
	views := make([]*UserView, 0, len(users))
	for i := range users {
		views = append(views, buildUserView(&users[i], true, isMembershipActive(&users[i]), s.d.Cfg))
	}
	// 批量补齐列表项的关注态与佩戴装扮（各一次查询，不随行数增长）。
	s.attachListContext(ctx, views, in.Actor)
	// 头像缩略图：整页一次批量解析
	s.attachUserImages(ctx, views...)
	return views, total, nil
}

// attachListContext 给一批用户视图补齐「按当前观察者算」的字段：
// is_followed + equipped_decorations。
//
// **两次查询搞定整页**，不做逐行查询：
//   - 关注集合：1 次 FollowingIDs（当前用户）
//   - 装扮：1 次 user_decorations IN (...) JOIN decorations
//
// 失败一律降级（不中断列表）：列表页少一个角标，比整页 500 好。
func (s *UserService) attachListContext(ctx context.Context, views []*UserView, actor Actor) {
	if len(views) == 0 {
		return
	}
	// ---- is_followed ----
	// 匿名：全部 false（bool 零值，字段照样输出，前端不用判 null）。
	if !actor.Anonymous() {
		following := map[string]struct{}{}
		if ids, err := s.followingIDs(ctx, actor.UserID); err == nil {
			for _, id := range ids {
				following[id] = struct{}{}
			}
		}
		for _, v := range views {
			// 自己永远不算「已关注自己」
			_, ok := following[v.ID]
			v.IsFollowed = ok && v.ID != actor.UserID
		}
	}
	// ---- equipped_decorations（一次批量）----
	ids := make([]string, 0, len(views))
	for _, v := range views {
		ids = append(ids, v.ID)
	}
	decos := s.userDecorationsBatch(ids)
	for _, v := range views {
		v.EquippedDecorations = decos[v.ID]
	}
}

// userDecorationsBatch 批量取「用户 → 佩戴中的装扮 map」。
//
// 返回 map[userID]map[decorationType]EquippedDecorationDto。
// 单次查询覆盖整页；某用户没戴任何装扮时不出现在 map 里（调用方赋 nil
// → dto 侧 omitempty 让字段整个不传，符合 docs/21）。
// userDecorationsBatch 是包级实现 —— 用户域和内容域（AuthorResolver）共用一份装配。
//
// 为什么抽成包级：`AuthorBriefDto.equipped_decorations`（文章列表/评论区的作者头像框）
// 由内容域装配，如果各写一份，两条路径迟早漂移（历史教训：同一字段两处装配，改一处漏一处）。
func (s *UserService) userDecorationsBatch(userIDs []string) map[string]map[string]dto.EquippedDecorationDto {
	if s.d == nil {
		return nil
	}
	return batchEquippedDecorations(s.d.DB, s.d.Logger, userIDs)
}

// batchEquippedDecorations 批量取多用户的佩戴装扮，按 userID → 装饰类型 分组。
func batchEquippedDecorations(db *gorm.DB, log *zap.Logger, userIDs []string) map[string]map[string]dto.EquippedDecorationDto {
	if len(userIDs) == 0 {
		return nil
	}
	rows, err := repository.UserDecorationRepo{}.FindUsingByUsers(db, userIDs)
	if err != nil {
		if log != nil {
			log.Warn("load equipped decorations failed")
		}
		return nil
	}
	out := make(map[string]map[string]dto.EquippedDecorationDto, len(rows))
	for _, r := range rows {
		key := decorationTypeKey(r.Type)
		if key == "" {
			continue
		}
		if out[r.UserID] == nil {
			out[r.UserID] = map[string]dto.EquippedDecorationDto{}
		}
		out[r.UserID][key] = dto.EquippedDecorationDto{
			ID:          r.DecorationID,
			Name:        r.Name,
			Type:        r.Type,
			ImageURL:    absoluteURL(nil, r.ImageURL),
			Rarity:      r.Rarity,
			BubbleColor: r.BubbleColor,
		}
	}
	return out
}

// decorationTypeKey model 装饰类型 → 对外 map key。
//
// **key 用大写枚举原值**（AVATAR_FRAME / COMMENT_BUBBLE / ACHIEVEMENT_BADGE），不是 snake_case。
//
// 依据原 NestJS 实现 `common/utils/user-decorator.util.ts:114`：
//
//	equippedDecorations[decoration.type] = transformDecorationToFrontend(decoration)
//
// key 直接取 `decoration.type` 的原值，而该枚举在库里就是大写
// （见 `model.DecorationTypeAvatarFrame` 等常量，也见原仓库
// `achievement/USER-DECORATIONS-INTEGRATION.md:47` 的
// `AVATAR_FRAME: { id, name, type, imageUrl, rarity }`）。
//
// 这**不是**违反「全站 snake_case」口径：那条规则管的是「字段名」，
// 这里是 map 的**动态 key**（key 本身是另一个枚举的取值），属于 docs/21 §四 认可的例外形态。
// 前端若按小写取值会拿不到 —— 改动前先看这段注释。
func decorationTypeKey(t string) string {
	switch t {
	case model.DecorationTypeAvatarFrame,
		model.DecorationTypeCommentBubble,
		model.DecorationTypeAchievementBadge:
		return t
	}
	return ""
}

// userDecorationsOne 单个用户的佩戴装扮（详情类接口用，等价于批量版的 len=1）。
func (s *UserService) userDecorationsOne(userID string) map[string]dto.EquippedDecorationDto {
	return s.userDecorationsBatch([]string{userID})[userID]
}

// CreateUserInput 管理员创建用户入参。
type CreateUserInput struct {
	Username   string   `json:"username"`
	Nickname   string   `json:"nickname"`
	Password   string   `json:"password"`
	Email      string   `json:"email"`
	Phone      string   `json:"phone"`
	RoleIDs    []string `json:"role_ids"`
	Wallet     float64  `json:"wallet"`
	InviteCode string   `json:"invite_code"`
	// VerificationCode 邮箱验证码（可空）：**非空才校验**，与 RegisterInput 同语义。
	VerificationCode string `json:"verification_code"`
}

// CreateUser 管理员创建用户（可指定角色/初始余额）。
func (s *UserService) CreateUser(ctx context.Context, in CreateUserInput) (*UserView, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	if in.Username == "" || in.Password == "" {
		return nil, errcode.ErrInvalidParam
	}
	if dup, err := s.d.Users.ExistsUsername(s.d.DB, in.Username, ""); err != nil {
		return nil, errcode.ErrInternal
	} else if dup {
		return nil, errcode.ErrUsernameExists
	}
	auth := NewAuthService(s.d)
	user, e := auth.Register(ctx, RegisterInput{
		Username: in.Username, Nickname: in.Nickname, Password: in.Password,
		Email: in.Email, Phone: in.Phone,
		// 邀请码与验证码必须显式转发（T-39a 教训：漏了这一段 = DTO 加了也没用）
		InviteCode:       in.InviteCode,
		VerificationCode: in.VerificationCode,
	})
	if e != nil {
		return nil, e
	}
	if len(in.RoleIDs) > 0 {
		roles, err := s.d.Roles.FindByIDs(s.d.DB, in.RoleIDs)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		for _, r := range roles {
			_ = s.d.Roles.AssignRoleToUser(s.d.DB, user.ID, r.ID)
		}
	}
	if in.Wallet > 0 {
		_ = s.d.Users.UpdateFields(s.d.DB, user.ID, map[string]interface{}{"wallet": in.Wallet})
	}
	user, err := s.d.Users.FindByID(s.d.DB, user.ID)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	v := buildUserView(user, false, isMembershipActive(user), s.d.Cfg)
	s.attachUserImages(ctx, v)
	return v, nil
}

// UpdateUserInput 管理员更新用户入参（20 字段，指针语义 nil 不改）。
//
// 与 dto.UpdateUserRequest 逐字段对齐。改造前只有 9 个资料字段 ——
// **封禁 / 会员调整 / 密码重置这些管理端真正要用的能力都写不了**（docs/28 §八）。
type UpdateUserInput struct {
	// 身份 3
	Username  *string `json:"username"`
	Password  *string `json:"password"`
	BirthDate *string `json:"birth_date"`
	// 资料 7（含 nick_id）
	// NickID 对外展示号码，字符串形态（JS 精度原因，见 UpdateProfileInput 注释）。
	NickID      *string `json:"nick_id"`
	Nickname    *string `json:"nickname"`
	Avatar      *string `json:"avatar"`
	Description *string `json:"description"`
	Background  *string `json:"background"`
	Address     *string `json:"address"`
	Gender      *string `json:"gender"`
	// 管理 3
	RoleIDs []string `json:"role_ids"`
	Wallet  *float64 `json:"wallet"`
	Status  *string  `json:"status"`
	// 邀请 1
	InviteCode *string `json:"invite_code"`
	// 封禁 2
	Banned    *string `json:"banned"`
	BanReason *string `json:"ban_reason"`
	// 会员 5
	MembershipLevel     *int    `json:"membership_level"`
	MembershipLevelName *string `json:"membership_level_name"`
	MembershipStatus    *string `json:"membership_status"`
	MembershipStartDate *string `json:"membership_start_date"`
	MembershipEndDate   *string `json:"membership_end_date"`
}

// parseFlexTime 宽松时间解析：RFC3339 优先，退化到 date-only。
//
// 管理端入参既有 "2026-11-27T10:00:00Z"（JS 的 ISO 串）也有 "2026-11-27"。
func parseFlexTime(v string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t, nil
	}
	return time.Parse("2006-01-02", v)
}

// UpdateUser 管理员更新用户（资料 + 角色 + 状态）。
// selfUpdatableFields 普通用户**改自己**时允许的字段（对齐原 NestJS
// `user.service.ts:877` 的 allowedFields）。
//
// 其余字段（password / role_ids / wallet / status / banned / ban_reason /
// membership_* / invite_code）本人一律不能改：
//
//	· password 走 POST /user/password/change（要旧密码校验），从这里改等于绕过
//	· role_ids / status / banned 是管理动作，本人改 = 提权 / 自我解封
//	· wallet 是余额，本人改 = 直接造钱
var selfUpdatableFields = map[string]bool{
	"username": true, "nickname": true, "avatar": true, "description": true,
	"background": true, "address": true, "gender": true, "birth_date": true,
	// nick_id 是「对外展示号码」，用户自己可以改（原 NestJS 白名单没有它，
	// 因为那时还没有这个字段；语义上它与 nickname 同级，属于资料不属管理）。
	"nick_id": true,
}

func (s *UserService) UpdateUser(ctx context.Context, id string, in UpdateUserInput, actor Actor) (*UserView, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	if id == "" {
		return nil, errcode.ErrInvalidParam
	}

	// ---- 权限与字段白名单（对齐原 NestJS user.service.ts:864-892）----
	//
	// 原版两层防护都在 service：中间件只要求 `user:update`（人人都有），
	// service 内再判「改别人要 user:manage」+「改自己只允许白名单字段」。
	//
	// 我们此前只看到中间件是 user:update 就判定「有提权风险」，把中间件收紧成
	// user:manage —— 结果普通用户连改自己头像都 403（2026-11-28 用户实测报障）。
	// 现在把防护放回正确的位置：中间件恢复 user:update，service 补这两层。
	isAdmin := actor.Has("user:manage")
	isSelf := actor.UserID != "" && actor.UserID == id
	if !isSelf && !isAdmin {
		return nil, errcode.ErrNoPermission
	}
	if isSelf && !isAdmin {
		// 改自己且非管理员：非白名单字段**静默剔除**（不是报错）。
		// 前端可能把整个 UserDto 回传（含 role_ids/wallet），报错会让「改昵称」这种正常操作失败。
		restrictSelfUpdate(&in)
	}

	before, err := s.d.Users.FindPlainByID(s.d.DB, id)
	if IsNotFound(err) {
		return nil, errcode.ErrUserNotExist
	}
	if err != nil {
		return nil, errcode.ErrInternal
	}
	wasComplete := isProfileComplete(before)
	fields := map[string]interface{}{}
	// ---- 身份 3 ----
	if in.Username != nil && *in.Username != "" {
		dup, err := s.d.Users.ExistsUsername(s.d.DB, *in.Username, id)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		if dup {
			return nil, errcode.ErrUsernameExists
		}
		fields["username"] = *in.Username
	}
	if in.Password != nil && *in.Password != "" {
		// 管理员重置密码：绝不能明文落库。与注册走同一个 hashPassword（bcrypt cost 10）。
		hash, err := hashPassword(*in.Password)
		if err != nil {
			return nil, errcode.ErrInternal
		}
		fields["password"] = hash
	}
	if in.BirthDate != nil && *in.BirthDate != "" {
		t, err := time.Parse("2006-01-02", *in.BirthDate)
		if err != nil {
			return nil, errcode.ErrInvalidParam
		}
		fields["birth_date"] = t
	}
	// ---- 资料 6 ----
	if v, ok, e := s.applyNickID(in.NickID, id); e != nil {
		return nil, e
	} else if ok {
		fields["nick_id"] = v
	}
	if in.Nickname != nil {
		fields["nickname"] = *in.Nickname
	}
	if in.Avatar != nil {
		fields["avatar"] = *in.Avatar
	}
	if in.Description != nil {
		fields["description"] = *in.Description
	}
	if in.Background != nil {
		fields["background"] = *in.Background
	}
	if in.Address != nil {
		fields["address"] = *in.Address
	}
	if in.Gender != nil && *in.Gender != "" {
		fields["gender"] = *in.Gender
	}
	// ---- 管理 3 ----
	if in.Wallet != nil {
		fields["wallet"] = *in.Wallet
	}
	if in.Status != nil && *in.Status != "" {
		fields["status"] = *in.Status
	}
	if in.InviteCode != nil {
		fields["invite_code"] = *in.InviteCode
	}
	// ---- 封禁 / 解封 2 ----
	// banned 传非空 = 封禁（顺带写 status + ban_reason）；传空串 = 解封（banned 置 NULL + status 回 ACTIVE）。
	// ban_reason 允许单独改（不动封禁状态），所以两段分开写。
	var revokeAllAt time.Time
	if in.Banned != nil {
		if *in.Banned == "" {
			fields["banned"] = nil // gorm map 写 nil → SQL NULL
			if in.Status == nil {
				fields["status"] = model.UserStatusActive
			}
		} else {
			t, perr := parseFlexTime(*in.Banned)
			if perr != nil {
				return nil, errcode.ErrInvalidParam
			}
			fields["banned"] = t
			// 撤 token 的时刻必须 >= 现在，否则封禁形同虚设：
			// 中间件判 `token.iat < logoutAllAt` 才拒。管理员若传一个**过去**的时间
			// （如「2020-01-01 就该封了」这种补录语义），现有 token 的 iat 全都晚于它
			// → status 写成了 BANNED 但 token 照样能用。实测复现过。
			revokeAllAt = t
			if now := time.Now(); revokeAllAt.Before(now) {
				revokeAllAt = now
			}
			if in.Status == nil {
				fields["status"] = model.UserStatusBanned
			}
			if in.BanReason != nil {
				fields["ban_reason"] = *in.BanReason
			}
		}
	} else if in.BanReason != nil {
		fields["ban_reason"] = *in.BanReason
	}
	// ---- 会员 5 ----
	if in.MembershipLevel != nil {
		fields["membership_level"] = *in.MembershipLevel
	}
	if in.MembershipLevelName != nil {
		fields["membership_level_name"] = *in.MembershipLevelName
	}
	if in.MembershipStatus != nil && *in.MembershipStatus != "" {
		fields["membership_status"] = *in.MembershipStatus
	}
	for k, v := range map[string]*string{
		"membership_start_date": in.MembershipStartDate,
		"membership_end_date":   in.MembershipEndDate,
	} {
		if v == nil {
			continue
		}
		if *v == "" {
			fields[k] = nil // 传空串 = 清空该时间
			continue
		}
		t, perr := parseFlexTime(*v)
		if perr != nil {
			return nil, errcode.ErrInvalidParam
		}
		fields[k] = t
	}
	// 一个字段都没有 → 空请求体是客户端 bug，静默成功会让管理员以为改过了。
	if len(fields) == 0 && len(in.RoleIDs) == 0 {
		return nil, errcode.ErrInvalidParam
	}
	if len(fields) > 0 {
		if err := s.d.Users.UpdateFields(s.d.DB, id, fields); err != nil {
			return nil, errcode.ErrInternal
		}
	}
	// 封禁落库成功后才撤 token：顺序反过来会出现「token 已撤、封禁没写进去」的窗口。
	if !revokeAllAt.IsZero() {
		if err := authtoken.SetLogoutAll(ctx, s.d.AuthTok, id, revokeAllAt); err != nil {
			s.d.Logger.Warn("ban revoke tokens failed user=" + id)
		}
	}
	if len(in.RoleIDs) > 0 {
		if err := s.d.DB.Exec("DELETE FROM user_roles WHERE user_id = ?", id).Error; err != nil {
			return nil, errcode.ErrInternal
		}
		for _, rid := range in.RoleIDs {
			if err := s.d.Roles.AssignRoleToUser(s.d.DB, id, rid); err != nil {
				return nil, errcode.ErrInternal
			}
		}
		// 角色变更 → 权限版本递增，令旧 token 失效。
		authtokenBump(ctx, s.d, []string{id})
	}
	user, err := s.d.Users.FindByID(s.d.DB, id)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	// 管理员补齐资料同样算「资料补全」，与本人更新保持一致的事件语义。
	if !wasComplete && isProfileComplete(user) {
		publishProfileCompleted(id)
	}
	view := buildUserView(user, true, isMembershipActive(user), s.d.Cfg)
	s.attachUserImages(ctx, view)
	view.Config = s.configOf(ctx, id) // 详情类返回，与 GET /user/{id} 一致
	return view, nil
}

// RemoveUser 删除用户（软删）。
//
// 同时硬删该用户的第三方登录绑定（user_oauth_binding）。
//
// 为什么必须一起删：绑定表的唯一索引是 (provider, openid) **不含 deleted_at**，
// 绑定本身也不走软删。只软删 user 行的话，那条绑定仍指向一个查不到的用户 ——
// 2026-12-22 线上：用户删号后用同一个 QQ 重新登录，unionid 命中这条死绑定，
// FindUserByID 被软删过滤 → 404 ErrUserNotExist，每次重试都撞同一条 → 永远登不回来。
// 硬删绑定让第三方身份被释放，用户可以用同一个 QQ / 微信重新注册。
// （登录侧也加了同样的兜底：命中指向已删用户的绑定时清理孤儿绑定并重建用户，
//
//	用于修复本次问题之前已经产生的死绑定。）
func (s *UserService) RemoveUser(ctx context.Context, id string) *errcode.Err {
	if e := s.d.ready(); e != nil {
		return e
	}
	if err := s.d.DB.Delete(&model.User{}, "id = ?", id).Error; err != nil {
		return errcode.ErrInternal
	}
	// 绑定唯一索引不含 deleted_at，必须 Unscoped 硬删；删失败只记日志不阻断删号
	// （登录侧的孤儿绑定兜底会兜住：命中指向已删用户的绑定会被清理并重建）。
	if err := s.d.DB.Unscoped().Delete(&model.UserOAuthBinding{}, "user_id = ?", id).Error; err != nil {
		s.d.Logger.Warn("remove user: drop oauth bindings failed", zap.String("userId", id), zapErr(err))
	}
	return nil
}

// GetConfig 当前用户配置（无则建默认）。
//
// 返回 dto.UserConfigDto 而不是 *model.UserProfile：
// 直接透传 model 会让数据库模型变成对外契约（remark 是 *string → 响应里出现 null，
// 且将来给表加列会自动泄漏到 API）。转换层是必要的隔离。
func (s *UserService) GetConfig(ctx context.Context, userID string) (*dto.UserConfigDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	p, err := s.d.Users.FindProfile(s.d.DB, userID)
	if err != nil {
		if !IsNotFound(err) {
			return nil, errcode.ErrInternal
		}
		p = &model.UserProfile{UserID: userID}
		if err := s.d.Users.CreateProfile(s.d.DB, p); err != nil {
			return nil, errcode.ErrInternal
		}
	}
	return userConfigDto(p), nil
}

// userConfigDto model.UserProfile → dto.UserConfigDto（空值规则见 docs/21）。
func userConfigDto(p *model.UserProfile) *dto.UserConfigDto {
	return &dto.UserConfigDto{
		// 三个审计字段：声明了就必须填，否则是假契约（前端拿到 "" 会误判为无效记录）。
		// 时间统一 RFC3339，与 toUserDto 同口径。
		ID:                        p.ID,
		CreatedAt:                 p.CreatedAt.Format(time.RFC3339),
		UpdatedAt:                 p.UpdatedAt.Format(time.RFC3339),
		UserID:                    p.UserID,
		ArticleCommissionRate:     p.ArticleCommissionRate,
		MembershipCommissionRate:  p.MembershipCommissionRate,
		ProductCommissionRate:     p.ProductCommissionRate,
		ServiceCommissionRate:     p.ServiceCommissionRate,
		EnableCustomCommission:    p.EnableCustomCommission,
		EnableSystemNotification:  p.EnableSystemNotification,
		EnableCommentNotification: p.EnableCommentNotification,
		EnableLikeNotification:    p.EnableLikeNotification,
		EnableFollowNotification:  p.EnableFollowNotification,
		EnableMessageNotification: p.EnableMessageNotification,
		EnableOrderNotification:   p.EnableOrderNotification,
		EnablePaymentNotification: p.EnablePaymentNotification,
		EnableInviteNotification:  p.EnableInviteNotification,
		EnableEmailNotification:   p.EnableEmailNotification,
		EnableSmsNotification:     p.EnableSmsNotification,
		EnablePushNotification:    p.EnablePushNotification,
		HideFavorites:             p.HideFavorites,
		HideComments:              p.HideComments,
		HideCollections:           p.HideCollections,
		HideFollowers:             p.HideFollowers,
		HideFollowings:            p.HideFollowings,
		HideTags:                  p.HideTags,
		WatermarkEnabled:          p.WatermarkEnabled,
		Remark:                    strOrEmpty(p.Remark),
	}
}

// UpdateConfigInput 配置更新入参（指针语义，nil 不改）。
//
// 24 个可写字段 = 响应 dto.UserConfigDto 的 28 字段减去 4 个只读字段
// （id / created_at / updated_at / user_id）。改造前只有 5 个佣金字段 →
// 前端「能读不能写」：设置页拉到 28 项，保存只能提交 5 项（docs/28 §三 B2）。
type UpdateConfigInput struct {
	// 佣金 5
	ArticleCommissionRate    *float64 `json:"article_commission_rate"`
	MembershipCommissionRate *float64 `json:"membership_commission_rate"`
	ProductCommissionRate    *float64 `json:"product_commission_rate"`
	ServiceCommissionRate    *float64 `json:"service_commission_rate"`
	EnableCustomCommission   *bool    `json:"enable_custom_commission"`

	// 通知 11
	EnableSystemNotification  *bool `json:"enable_system_notification"`
	EnableCommentNotification *bool `json:"enable_comment_notification"`
	EnableLikeNotification    *bool `json:"enable_like_notification"`
	EnableFollowNotification  *bool `json:"enable_follow_notification"`
	EnableMessageNotification *bool `json:"enable_message_notification"`
	EnableOrderNotification   *bool `json:"enable_order_notification"`
	EnablePaymentNotification *bool `json:"enable_payment_notification"`
	EnableInviteNotification  *bool `json:"enable_invite_notification"`
	EnableEmailNotification   *bool `json:"enable_email_notification"`
	EnableSmsNotification     *bool `json:"enable_sms_notification"`
	EnablePushNotification    *bool `json:"enable_push_notification"`

	// 隐私 6
	HideFavorites   *bool `json:"hide_favorites"`
	HideComments    *bool `json:"hide_comments"`
	HideCollections *bool `json:"hide_collections"`
	HideFollowers   *bool `json:"hide_followers"`
	HideFollowings  *bool `json:"hide_followings"`
	HideTags        *bool `json:"hide_tags"`

	// 其他 2
	WatermarkEnabled *bool   `json:"watermark_enabled"`
	Remark           *string `json:"remark"`
}

// UpdateConfig 更新用户配置（PATCH /user/config，全 24 字段统一入口）。
//
// 保留「一个字段都没传 → ErrInvalidParam」：空请求体是客户端 bug，
// 静默成功会让前端以为保存了。
func (s *UserService) UpdateConfig(ctx context.Context, userID string, in UpdateConfigInput) *errcode.Err {
	if _, e := s.GetConfig(ctx, userID); e != nil {
		return e
	}
	fields := configFields(in)
	if len(fields) == 0 {
		return errcode.ErrInvalidParam
	}
	if err := s.d.Users.UpdateProfile(s.d.DB, userID, fields); err != nil {
		return errcode.ErrInternal
	}
	return nil
}

// configFields 入参 → gorm 列名映射（只映射非 nil）。
//
// 逐个手写而不是反射：反射能少 40 行，但把「字段名 → 列名」的对应关系藏起来，
// 拼错列名时 gorm 会静默忽略该字段（UpdateProfile 走 map，未知键不报错）——
// 设置页保存了但没生效，是最难查的一类 bug。手写至少能 grep 到。
func configFields(in UpdateConfigInput) map[string]interface{} {
	f := map[string]interface{}{}
	setF := func(k string, v *float64) {
		if v != nil {
			f[k] = *v
		}
	}
	setB := func(k string, v *bool) {
		if v != nil {
			f[k] = *v
		}
	}
	// 佣金
	setF("article_commission_rate", in.ArticleCommissionRate)
	setF("membership_commission_rate", in.MembershipCommissionRate)
	setF("product_commission_rate", in.ProductCommissionRate)
	setF("service_commission_rate", in.ServiceCommissionRate)
	setB("enable_custom_commission", in.EnableCustomCommission)
	// 通知
	setB("enable_system_notification", in.EnableSystemNotification)
	setB("enable_comment_notification", in.EnableCommentNotification)
	setB("enable_like_notification", in.EnableLikeNotification)
	setB("enable_follow_notification", in.EnableFollowNotification)
	setB("enable_message_notification", in.EnableMessageNotification)
	setB("enable_order_notification", in.EnableOrderNotification)
	setB("enable_payment_notification", in.EnablePaymentNotification)
	setB("enable_invite_notification", in.EnableInviteNotification)
	setB("enable_email_notification", in.EnableEmailNotification)
	setB("enable_sms_notification", in.EnableSmsNotification)
	setB("enable_push_notification", in.EnablePushNotification)
	// 隐私
	setB("hide_favorites", in.HideFavorites)
	setB("hide_comments", in.HideComments)
	setB("hide_collections", in.HideCollections)
	setB("hide_followers", in.HideFollowers)
	setB("hide_followings", in.HideFollowings)
	setB("hide_tags", in.HideTags)
	// 其他
	setB("watermark_enabled", in.WatermarkEnabled)
	if in.Remark != nil {
		f["remark"] = *in.Remark
	}
	return f
}

// NotificationInput 通知开关入参。
type NotificationInput struct {
	EnableSystemNotification  *bool `json:"enable_system_notification"`
	EnableCommentNotification *bool `json:"enable_comment_notification"`
	EnableLikeNotification    *bool `json:"enable_like_notification"`
	EnableFollowNotification  *bool `json:"enable_follow_notification"`
	EnableMessageNotification *bool `json:"enable_message_notification"`
	EnableOrderNotification   *bool `json:"enable_order_notification"`
	EnablePaymentNotification *bool `json:"enable_payment_notification"`
	EnableInviteNotification  *bool `json:"enable_invite_notification"`
	EnableEmailNotification   *bool `json:"enable_email_notification"`
	EnableSmsNotification     *bool `json:"enable_sms_notification"`
	EnablePushNotification    *bool `json:"enable_push_notification"`
}

// UpdateNotifications 更新通知设置。
func (s *UserService) UpdateNotifications(ctx context.Context, userID string, in NotificationInput) *errcode.Err {
	if _, e := s.GetConfig(ctx, userID); e != nil {
		return e
	}
	pairs := []struct {
		key string
		val *bool
	}{
		{"enable_system_notification", in.EnableSystemNotification},
		{"enable_comment_notification", in.EnableCommentNotification},
		{"enable_like_notification", in.EnableLikeNotification},
		{"enable_follow_notification", in.EnableFollowNotification},
		{"enable_message_notification", in.EnableMessageNotification},
		{"enable_order_notification", in.EnableOrderNotification},
		{"enable_payment_notification", in.EnablePaymentNotification},
		{"enable_invite_notification", in.EnableInviteNotification},
		{"enable_email_notification", in.EnableEmailNotification},
		{"enable_sms_notification", in.EnableSmsNotification},
		{"enable_push_notification", in.EnablePushNotification},
	}
	fields := map[string]interface{}{}
	for _, p := range pairs {
		if p.val != nil {
			fields[p.key] = *p.val
		}
	}
	if len(fields) == 0 {
		return errcode.ErrInvalidParam
	}
	if err := s.d.Users.UpdateProfile(s.d.DB, userID, fields); err != nil {
		return errcode.ErrInternal
	}
	return nil
}

// CheckMembership 检查并更新单用户会员状态（到期自动转 INACTIVE）。
func (s *UserService) CheckMembership(ctx context.Context, userID string) (*dto.MembershipCheckDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	user, err := s.d.Users.FindPlainByID(s.d.DB, userID)
	if IsNotFound(err) {
		return nil, errcode.ErrUserNotExist
	}
	if err != nil {
		return nil, errcode.ErrInternal
	}
	active := isMembershipActive(user)
	if !active && user.MembershipStatus == model.MembershipStatusActive {
		_ = s.d.Users.UpdateFields(s.d.DB, userID, map[string]interface{}{
			"membership_status":     model.MembershipStatusInactive,
			"membership_level":      0,
			"membership_level_name": "普通用户",
		})
	}
	return &dto.MembershipCheckDto{UserID: userID, IsMember: active}, nil
}

// BatchCheckMembership 批量检查会员状态。
func (s *UserService) BatchCheckMembership(ctx context.Context) (*dto.BatchMembershipCheckDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	now := time.Now()
	tx := s.d.DB.Model(&model.User{}).
		Where("membership_status = ? AND membership_end_date IS NOT NULL AND membership_end_date < ?",
			model.MembershipStatusActive, now).
		Updates(map[string]interface{}{
			"membership_status":     model.MembershipStatusInactive,
			"membership_level":      0,
			"membership_level_name": "普通用户",
		})
	if tx.Error != nil {
		return nil, errcode.ErrInternal
	}
	return &dto.BatchMembershipCheckDto{Updated: tx.RowsAffected}, nil
}

// FavoriteItem 收藏项（文章简要）。
type FavoriteItem struct {
	ArticleID   string    `json:"article_id"`
	Title       string    `json:"title"`
	Cover       *string   `json:"cover"`
	Summary     *string   `json:"summary"`
	AuthorID    *string   `json:"author_id"`
	FavoritedAt time.Time `json:"favorited_at"`
}

// ListFavorites 我的收藏（article_favorites 分页）。
func (s *UserService) ListFavorites(ctx context.Context, userID string, page, limit int) ([]FavoriteItem, int64, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, 0, e
	}
	page, limit = normPage(page, limit)
	var total int64
	base := s.d.DB.Model(&model.ArticleFavorite{}).Where("user_id = ?", userID)
	if err := base.Count(&total).Error; err != nil {
		return nil, 0, errcode.ErrInternal
	}
	var favs []model.ArticleFavorite
	if err := s.d.DB.Where("user_id = ?", userID).
		Order("created_at DESC").Offset((page - 1) * limit).Limit(limit).
		Find(&favs).Error; err != nil {
		return nil, 0, errcode.ErrInternal
	}
	items := make([]FavoriteItem, 0, len(favs))
	if len(favs) == 0 {
		return items, total, nil
	}
	ids := make([]string, 0, len(favs))
	for _, f := range favs {
		ids = append(ids, f.ArticleID)
	}
	var articles []model.Article
	_ = s.d.DB.Where("id IN ?", ids).Find(&articles).Error
	byID := make(map[string]model.Article, len(articles))
	for _, a := range articles {
		byID[a.ID] = a
	}
	for _, f := range favs {
		item := FavoriteItem{ArticleID: f.ArticleID, FavoritedAt: f.CreatedAt}
		if a, ok := byID[f.ArticleID]; ok {
			item.Title = a.Title
			item.Cover = a.Cover
			item.Summary = a.Summary
			item.AuthorID = a.AuthorID
		}
		items = append(items, item)
	}
	return items, total, nil
}

// FavoriteDetail 单条收藏详情（不存在返回 nil）。
func (s *UserService) FavoriteDetail(ctx context.Context, userID, articleID string) (*dto.FavoriteDetailDto, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	var fav model.ArticleFavorite
	err := s.d.DB.Where("user_id = ? AND article_id = ?", userID, articleID).First(&fav).Error
	if IsNotFound(err) {
		return &dto.FavoriteDetailDto{Favorited: false}, nil
	}
	if err != nil {
		return nil, errcode.ErrInternal
	}
	var article model.Article
	if err := s.d.DB.Where("id = ?", articleID).First(&article).Error; err != nil && !IsNotFound(err) {
		return nil, errcode.ErrInternal
	}
	return &dto.FavoriteDetailDto{
		Favorited: true, FavoritedAt: fav.CreatedAt.Format(time.RFC3339),
		Article: &dto.FavoriteItemDto{
			ArticleID: articleID, Title: article.Title,
			Cover: normalizeUploadURL(s.d.Cfg, strOrEmpty(article.Cover)), Summary: strOrEmpty(article.Summary),
			AuthorID: strOrEmpty(article.AuthorID), FavoritedAt: fav.CreatedAt.Format(time.RFC3339),
		},
	}, nil
}

// authtokenBump 批量递增权限版本（权限/角色变更后令旧 token 失效）。
func authtokenBump(ctx context.Context, d *Deps, userIDs []string) {
	if d.Redis == nil || len(userIDs) == 0 {
		return
	}
	for _, id := range userIDs {
		authtokenBumpOne(ctx, d, id)
	}
}

// var _ 保证 gorm 与 middleware 引用不被优化掉（跨包类型在别处使用）。
var (
	_ = gorm.ErrRecordNotFound
	_ = middleware.CtxUserKey
)

// ViewUser 对外暴露用户视图构造（handler 层拼装响应用；masked 控制手机/邮箱掩码）。
// ViewUser 包级视图构造 —— **仅限测试/无 Deps 的场景**，图片地址只输出相对路径。
//
// 2026-12-02 起生产代码禁用：所有出口的图片 URL 必须拼 upload_url（用户指定）。
// 有 Deps 的地方一律走 ViewUserWithConfig。
func ViewUser(u *model.User, masked bool) *UserView {
	return buildUserView(u, masked, isMembershipActive(u), nil)
}

// attachUserImages 批量填充用户头像/背景的缩略图尺寸（整页一次查询）。
//
// 交给调用方在列表/详情返回前调用；包级 buildUserView 没有 DB 访问能力，
// 所以缩略图只能在有 Deps 的方法里补。origin 已在 buildUserView 里填好。
func (s *UserService) attachUserImages(ctx context.Context, views ...*UserView) {
	if s == nil || s.d == nil || len(views) == 0 {
		return
	}
	r := imageResolverOr(s.d.Images)
	if r == nil {
		return
	}
	urls := make([]string, 0, len(views)*2)
	for _, v := range views {
		if v == nil {
			continue
		}
		if v.Avatar.Origin != "" {
			urls = append(urls, v.Avatar.Origin)
		}
		if v.Background.Origin != "" {
			urls = append(urls, v.Background.Origin)
		}
	}
	if len(urls) == 0 {
		return
	}
	m := r.Batch(ctx, urls)
	for _, v := range views {
		if v == nil {
			continue
		}
		if v.Avatar.Origin != "" {
			v.Avatar = m[stripToRelPath(v.Avatar.Origin)]
		}
		if v.Background.Origin != "" {
			v.Background = m[stripToRelPath(v.Background.Origin)]
		}
	}
}

// ViewUserWithConfig 带配置的用户视图构造（图片地址按 upload_url 拼绝对地址）。
// handler 层应优先用它，避免响应里出现「有的图是绝对地址、有的是相对路径」。
func (s *UserService) ViewUserWithConfig(u *model.User, masked bool) *UserView {
	return buildUserView(u, masked, isMembershipActive(u), s.d.Cfg)
}

// Deps 暴露共享依赖（handler 层构造其它 service 时复用同一套依赖）。
func (s *UserService) Deps() *Deps { return s.d }

// IsMember 会员是否有效（对外暴露给 handler 拼装响应）。
func IsMember(u *model.User) bool { return isMembershipActive(u) }

// LoginResult 组装登录成功的响应（用户字段**扁平展开**，不嵌套在 user 里）。
//
// 所有登录入口（账密 / 短信 / 微信 web+app / QQ web+app / GitHub）都必须走这里。
// 不要在 handler 里手写 gin.H —— 之前 4 处手写导致「dto 声明一份、运行时另一份」，
// 字段加漏了编译期发现不了（docs/21 §四之三 契约漂移）。
// LoginResult 组装登录返回体（**UserService 方法**，2026-12-02 改）。
//
// 为什么从包级函数改成方法：包级函数拿不到 Deps，之前只能调 ViewUser 传 nil cfg，
// 导致**所有登录入口**（密码/注册/短信/4 个 OAuth）返回的 avatar/background 都是
// 相对路径 /uploads/...，而 profile 接口是绝对地址 —— 同一个用户两种地址形态，
// 前端拼接后一半图挂掉。改成方法后走 s.d.Cfg，图片一律按 upload_url 拼绝对地址。
func (s *UserService) LoginResult(u *model.User, token, refresh string) *dto.LoginResultDto {
	return &dto.LoginResultDto{UserDto: *s.ViewUserWithConfig(u, true), Token: token, RefreshToken: refresh}
}

// ---------- 用户搜索（GET /search/users，公开） ----------

// ListUsersForSearch 用户搜索（公开端点）。
//
// 与 ListUsers 的三点差异（都不改 ListUsers，避免影响管理端）：
//  1. 返回 dto.UserSearchItemDto —— **不含 email/phone/wallet** 等敏感字段
//     （UserDto 面向管理端，直接拿来给公开搜索 = 把全站用户联系方式暴露给任何人）；
//  2. 填 is_followed（搜索卡片要显示「已关注」态，前端原本只能等用户点一次才准）；
//  3. 只在登录时查关注关系；游客（actor 为空）跳过，省一次查询。
func (s *UserService) ListUsersForSearch(ctx context.Context, actor Actor, page, limit int, keyword string) ([]*dto.UserSearchItemDto, int64, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, 0, e
	}
	page, limit = normPage(page, limit)
	users, total, err := s.d.Users.List(s.d.DB, page, limit, keyword)
	if err != nil {
		return nil, 0, errcode.ErrInternal
	}
	out := make([]*dto.UserSearchItemDto, 0, len(users))
	if len(users) == 0 {
		return out, total, nil
	}

	// 关注关系：一次查全量（不按用户逐个查，避免 N+1）。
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
	return out, total, nil
}

// followingIDs 当前用户关注的人（空 userID 返回空集）。
func (s *UserService) followingIDs(ctx context.Context, userID string) ([]string, error) {
	if userID == "" {
		return nil, nil
	}
	return s.d.Users.FollowingIDs(s.d.DB, userID)
}

// restrictSelfUpdate 剔除普通用户改自己时不允许的字段（静默，不报错）。
//
// 与 selfUpdatableFields 配合：白名单之外的字段一律置 nil，
// 后续 configFields 之外的写入逻辑自然不会处理它们。
// role_ids 单独处理（它是切片，且只有管理员能改）。
func restrictSelfUpdate(in *UpdateUserInput) {
	if !selfUpdatableFields["username"] {
		in.Username = nil
	}
	if !selfUpdatableFields["nickname"] {
		in.Nickname = nil
	}
	if !selfUpdatableFields["avatar"] {
		in.Avatar = nil
	}
	if !selfUpdatableFields["description"] {
		in.Description = nil
	}
	if !selfUpdatableFields["background"] {
		in.Background = nil
	}
	if !selfUpdatableFields["address"] {
		in.Address = nil
	}
	if !selfUpdatableFields["gender"] {
		in.Gender = nil
	}
	if !selfUpdatableFields["birth_date"] {
		in.BirthDate = nil
	}
	// 以下与管理/资金相关，本人一律不可改
	in.Password = nil
	in.Wallet = nil
	in.Status = nil
	in.InviteCode = nil
	in.Banned = nil
	in.BanReason = nil
	in.MembershipLevel = nil
	in.MembershipLevelName = nil
	in.MembershipStatus = nil
	in.MembershipStartDate = nil
	in.MembershipEndDate = nil
	in.RoleIDs = nil
}
