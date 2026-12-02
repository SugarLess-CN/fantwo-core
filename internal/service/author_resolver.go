// Package service 用户域对其它业务域暴露的跨域能力。
//
// 两个接口/实现：
//   - AuthorResolver（内容域定义）：批量解析作者展示信息，避免 N+1；
//   - FollowProvider（本文件定义）：提供「关注流」所需的 followee ID 集合，
//     内容域 /article?type=following 直接消费，不再自行查关注表。
package service

import (
	"context"

	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
)

// FollowProvider 关注关系提供者（跨域接口，由 user 域实现）。
type FollowProvider interface {
	// FollowingIDs 返回 userID 关注的用户 ID 列表（空列表表示未关注任何人）。
	FollowingIDs(ctx context.Context, userID string) ([]string, error)
}

// UserAuthorResolver 作者信息解析器实现（AuthorResolver + FollowProvider）。
type UserAuthorResolver struct {
	d *Deps
}

// NewUserAuthorResolver 构造。
func NewUserAuthorResolver(d *Deps) *UserAuthorResolver { return &UserAuthorResolver{d: d} }

// ResolveAuthors 批量解析作者简要信息（单次 IN 查询，无 N+1）。
// DB 不可用或查询失败时返回空 map（内容域视图退化为只输出 authorId，不报错）。
func (r *UserAuthorResolver) ResolveAuthors(ctx context.Context, userIDs []string, viewerID string) (map[string]AuthorBrief, error) {
	out := make(map[string]AuthorBrief, len(userIDs))
	if r == nil || r.d == nil || r.d.DB == nil || len(userIDs) == 0 {
		return out, nil
	}
	// 去重，避免 IN 列表重复。
	uniq := make([]string, 0, len(userIDs))
	seen := make(map[string]struct{}, len(userIDs))
	for _, id := range userIDs {
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return out, nil
	}
	var users []model.User
	// 查完整用户行（DB 层要完整才能取到展示字段），但**对外只经 authorBrief() 提取
	// 白名单字段** —— 敏感列在 model 里存在，在响应里不存在。
	if err := r.d.DB.Where("id IN ?", uniq).Find(&users).Error; err != nil {
		r.d.Logger.Warn("ResolveAuthors 查询失败: " + err.Error())
		return out, err
	}
	// 作者佩戴的装扮：**一次批量查询**（与用户域共用 batchEquippedDecorations）。
	//
	// 此前 AuthorBriefDto.equipped_decorations 只有声明、全仓无填充点 ——
	// 文章列表 / 评论区的作者头像框因此一直不显示。
	decos := batchEquippedDecorations(r.d.DB, r.d.Logger, uniq)
	// 关注态：**一次批量查询**（viewerID → 这批作者里他关注了谁）。
	//
	// 此前 AuthorBrief.IsFollowed 只有声明、全仓零赋值 → 文章/评论的
	// author.is_followed **恒为 false**（关注了也显示未关注）。
	// 未登录（viewerID 为空）时整个跳过，全部保持 false —— 语义正确。
	followSet := map[string]bool{}
	if viewerID != "" {
		if fs, err := r.d.Users.FollowingSet(r.d.DB, viewerID, uniq); err == nil {
			followSet = fs
		} else {
			r.d.Logger.Warn("批量查询关注态失败: " + err.Error())
		}
	}
	// 认证角标：**一次批量查询**（这批作者里谁已通过认证）。
	//
	// 此前 AuthorBrief.Certification 只有声明、全仓零填充 → author.certification 恒不传。
	// 与 is_followed / equipped_decorations 是同一类「声明了没接线」，这是最后一处。
	certMap, cerr := r.d.Users.FindApprovedCertsBatch(r.d.DB, uniq)
	if cerr != nil {
		r.d.Logger.Warn("批量查询认证失败: " + cerr.Error())
	}
	// 类型名映射同样只查一次（身份类型是字典表，行数个位数）
	certTypeNames, nerr := r.d.Users.CertTypeNameMap(r.d.DB)
	if nerr != nil {
		r.d.Logger.Warn("查询认证类型名失败: " + nerr.Error())
	}
	for i := range users {
		u := &users[i]
		// 显式提取作者字段（authorBrief 是唯一搬运点，敏感字段进不来）
		brief := authorBrief(u)
		// 认证只暴露角标需要的三项（type/real_name/slogan），材料与审核意见不外传
		if c, ok := certMap[u.ID]; ok && c != nil {
			// 身份展示名（「创作者」「观测者」…）—— 前端不必自己维护 code→中文 映射表
			name := certTypeNames[c.Type]
			if name == "" {
				name = c.Type // 类型被后台删过就退回 code，不留空白
			}
			brief.Certification = &dto.CertificationBriefDto{
				Type:     c.Type,
				TypeName: name,
				RealName: strOrEmpty(c.RealName),
				Slogan:   strOrEmpty(c.Slogan),
			}
		}
		// 没装扮时保持 nil + omitempty → 整个字段不传（不是 null）
		if d, ok := decos[u.ID]; ok {
			brief.EquippedDecorations = d
		}
		// 不关注自己（自己看自己的文章时 is_followed 恒 false）
		brief.IsFollowed = followSet[u.ID] && u.ID != viewerID
		out[u.ID] = brief
	}
	return out, nil
}

// FollowingIDs 关注列表（FollowProvider 实现；仅 ID，供关注流过滤）。
func (r *UserAuthorResolver) FollowingIDs(ctx context.Context, userID string) ([]string, error) {
	if r == nil || r.d == nil || r.d.DB == nil || userID == "" {
		return []string{}, nil
	}
	ids, err := r.d.Users.FollowingIDs(r.d.DB, userID)
	if err != nil {
		return []string{}, err
	}
	return ids, nil
}

// FollowingIDs 用户服务侧同一能力（handler 或其它 service 直接调用）。
func (s *UserService) FollowingIDs(ctx context.Context, userID string) ([]string, *errcode.Err) {
	if e := s.d.ready(); e != nil {
		return nil, e
	}
	ids, err := s.d.Users.FollowingIDs(s.d.DB, userID)
	if err != nil {
		return nil, errcode.ErrInternal
	}
	return ids, nil
}
