package handler

import (
	"github.com/SugarLess-CN/fantwo-core/internal/dto"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/response"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/gin-gonic/gin"
)

// 用户推荐（T-51，2026-12-10）。两个出口都是 **NoAuth**，未登录可用。

// RecommendRecent GET /user/recommend/recent（NoAuth）。
//
//	@Summary	最近注册用户（未登录可用，默认 100 条）
//	@Description	按注册时间倒序返回可公开用户，用于「新人推荐」位。
//	@Description	条数由 user_recommend_recent_max 配置（**默认 100，管理员可上下调整**）。
//	@Description	客户端 limit 只能要得更少 —— 传超过配置值时按配置截断，不能借参数拉全表。
//	@Description	自动排除封禁 / 注销 / 已删除用户。返回字段不含 email/phone/wallet。
//	@Description	限流：每身份每小时 user_recommend_recent_rate 次（默认 120），超限 10006。
//	@Tags		用户
//	@Produce	json
//	@Param		limit query integer false "条数（可选；超过服务端配置值时按配置截断）" example(20)
//	@Success	200	{object}	dto.ResponseBody{data=dto.UserRecommendListDto}
//	@Failure	429	{object}	dto.ResponseBody	"请求过于频繁（10006）"
//	@ID			UserController_recommendRecent
//	@Router		/user/recommend/recent [get]
func (h *UserHandler) RecommendRecent(c *gin.Context) {
	actor := actorOf(c)
	list, total, e := h.svc.RecentUsers(c.Request.Context(), service.RecommendUsersInput{
		Actor:   actor,
		Limit:   queryInt(c, "limit", 0),
		RateKey: service.RecommendRateKey(actor.UserID, c.ClientIP()),
	})
	if e != nil {
		response.Fail(c, e)
		return
	}
	response.Success(c, recommendBody(list, total))
}

// RecommendRandom GET /user/recommend/random（NoAuth）。
//
//	@Summary	随机推荐用户（未登录可用，有刷新频率限制）
//	@Description	随机返回可公开用户，用于「发现创作者」位，支持「换一批」。
//	@Description	⚠️ **防刷**：每身份每小时 user_recommend_random_rate 次（默认 30），
//	@Description	超限返回 10006 / HTTP 429。登录按 user_id 计、未登录按 IP 计 ——
//	@Description	换 device-id 无法绕过（那是客户端自报的，不作为限流身份）。
//	@Description	每次条数由 user_recommend_random_size 配置（默认 12，上限 50）。
//	@Description	exclude_ids 传上一批的 id（逗号分隔）可实现「换一批」不重复。
//	@Description	自动排除封禁 / 注销 / 已删除用户。返回字段不含 email/phone/wallet。
//	@Tags		用户
//	@Produce	json
//	@Param		limit query integer false "条数（可选；超过配置值时按配置截断）" example(12)
//	@Param		exclude_ids query string false "换一批：排除的用户 ID，逗号分隔" example(id1,id2)
//	@Success	200	{object}	dto.ResponseBody{data=dto.UserRecommendListDto}
//	@Failure	429	{object}	dto.ResponseBody	"刷新过于频繁（10006）"
//	@ID			UserController_recommendRandom
//	@Router		/user/recommend/random [get]
func (h *UserHandler) RecommendRandom(c *gin.Context) {
	actor := actorOf(c)
	list, total, e := h.svc.RandomUsers(c.Request.Context(), service.RecommendUsersInput{
		Actor:      actor,
		Limit:      queryInt(c, "limit", 0),
		ExcludeIDs: splitIDs(c.Query("exclude_ids")),
		RateKey:    service.RecommendRateKey(actor.UserID, c.ClientIP()),
	})
	if e != nil {
		response.Fail(c, e)
		return
	}
	response.Success(c, recommendBody(list, total))
}

// recommendBody 组装响应（list 为 nil 时给 []，遵守 docs/21 空值规范）。
func recommendBody(list []*dto.UserSearchItemDto, total int64) dto.UserRecommendListDto {
	items := make([]dto.UserSearchItemDto, 0, len(list))
	for _, it := range list {
		if it != nil {
			items = append(items, *it)
		}
	}
	return dto.UserRecommendListDto{List: items, Total: total, Limit: len(items)}
}

// SitemapUsers GET /user/sitemap（NoAuth，F-023）。
//
//	@Summary	用户 sitemap 条目（公开，构建期用）
//	@Description	未登录可用。只返回 id / created_at / updated_at，供前端 sitemap.ts 生成 /account/{id}。
//	@Description	自动排除封禁 / 注销 / 已删除用户。
//	@Description	⚠️ 不要用 GET /user 代替 —— 那是管理端全量列表（含 email/phone），需 user:manage，
//	@Description	构建期无 cookie 必 401。本端点就是为替代它而设。
//	@Tags		用户
//	@Produce	json
//	@Param		page	query	integer	false	"页码"	default(1)	example(1)
//	@Param		limit	query	integer	false	"每页条数（上限 500）"	default(100)	example(100)
//	@Success	200	{object}	dto.ResponseBody{data=[]dto.UserSitemapItemDto}
//	@ID			UserController_sitemapUsers
//	@Router		/user/sitemap [get]
func (h *UserHandler) SitemapUsers(c *gin.Context) {
	page := queryInt(c, "page", 1)
	limit := queryInt(c, "limit", 100)
	list, e := h.svc.PublicSitemapUsers(c.Request.Context(), page, limit)
	if e != nil {
		response.Fail(c, e)
		return
	}
	response.Success(c, list)
}
