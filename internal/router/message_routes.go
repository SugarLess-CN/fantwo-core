// Package router 消息域路由注册（站内消息 / 私信 / 拉黑 / WS）。
//
// 挂载约定：全部在 /api/v1 之下（骨架全局前缀），与源端 @Controller("message")
// 的路径一一对应；WS 端点 /api/v1/ws-message 对齐原 Socket.io namespace /ws-message。
//
// 路由顺序注意：/message/search、/message/unread/count、/message/private/* 等静态段
// 必须先于 /message/:id 注册，避免被参数段吞掉（gin 允许静态+参数同层共存，
// 但显式按「静态优先」排列更稳妥）。
package router

import (
	"github.com/SugarLess-CN/fantwo-core/internal/handler"
	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/authtoken"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
	"github.com/SugarLess-CN/fantwo-core/internal/ws"
	"github.com/gin-gonic/gin"
)

// RegisterMessageRoutes 注册消息域全部路由（19 个 REST 操作 + 1 个 WS 端点）。
//
// DB 为 nil 时仍注册（handler 内 ready() 返回 503），保证路由表稳定、前端可探测。
// RegisterMessageRoutes 消息域路由。
//
// engine 用于在**根路径**挂 /ws-message：原 NestJS 的 namespace 在根路径（不在 /api/v1 下），
// 移动端连的就是 /ws-message。此前只注册了 /api/v1/ws-message → 客户端 404 →
// WS 连不上 → 消息发不出去、会话列表恒空（2026-12-02 线上实测）。
// 两条路径都注册，新老客户端都能连。
func RegisterMessageRoutes(v1 *gin.RouterGroup, engine *gin.Engine, opt Option) {
	// 1) WS 网关：先建 hub 与业务回调，再交给 service 作推送通道
	hub := ws.NewHub()
	go hub.Run()

	publisher := &handler.MsgPublisher{}
	msgSvc := service.NewMessageService(opt.DB, publisher)
	privSvc := service.NewPrivateMessageService(opt.DB, publisher)
	presenceSvc := service.NewMessagePresenceService(opt.DB, opt.Redis)

	gateway := ws.NewMsgGateway(
		hub,
		handler.MsgWSAuth(opt.Signer, msgSvc),
		handler.MsgDispatch(msgSvc, privSvc),
		presenceAdapter{presenceSvc},
	)
	publisher.Gateway = gateway

	h := &handler.MessageHandler{Svc: msgSvc, Priv: privSvc, Presence: presenceSvc}

	// 2) WS 端点（token 走 query/header，源端同语义；不走 JWT 中间件）
	v1.GET("/ws-message", gateway.Handler)
	// socket.io 协议端点（2026-12-02 用户指定：后端支持 socket.io）。
	//
	// App 连的是 /socket.io/?EIO=4（socket.io v4 线协议），与原生 WebSocket 帧格式不同。
	// 复用同一个 hub / Auth / Dispatch / Presence —— 业务代码一份，两种协议的客户端都能连，
	// 且 REST 发私信时 Hub.SendToUser 能同时推到两边。
	//
	// 必须用 Any：Engine.IO 握手先走 HTTP 长轮询（GET + POST /socket.io/），再升级 WebSocket。
	// opt.Redis 为 nil（降级启动 / 本地无 Redis）时 adapter 不装，退化为单实例内存模式；
	// 非 nil 时装 Redis adapter，多实例间房间/广播互通。
	sio := ws.NewSIOGateway(hub, gateway.Auth, gateway.Dispatch, presenceAdapter{presenceSvc}, "/socket.io/", opt.Redis)
	publisher.SIO = sio
	// 只注册通配这一条：gin 不允许 "/socket.io/" 与 "/socket.io/*path" 并存（启动 panic），
	// 而 *path 可匹配空串，/socket.io/ 与 /socket.io/?EIO=4 都能命中。
	engine.Any("/socket.io/*path", gin.WrapH(sio.Handler()))

	// 兼容原客户端：根路径 /ws-message（原 NestJS namespace 位置）。
	// 注意必须拿 engine 注册 —— 实测 v1.Group("..") 会被 gin 拼成 /api/ws-message，
	// 不是根路径，别用那个写法。
	if engine != nil {
		engine.GET("/ws-message", gateway.Handler)
	}

	// 3) REST：登录态统一由中间件保证（DB 不可用时 handler 返回 503）
	auth := v1.Group("", middleware.JWTAuthV2(opt.Signer, authtoken.NewRedisStore(opt.Redis)))
	{
		msg := auth.Group("/message")
		{
			// 创建/更新需 message:manage，删除需 message:delete（对齐源端 @Permissions）
			msg.POST("", middleware.RequirePermissions("message:manage"), h.Create)

			// 静态段优先于 :id
			msg.GET("/search", h.Search)
			msg.GET("/unread/count", h.UnreadCount)
			msg.POST("/read-all", h.MarkAllRead)
			msg.POST("/batch", h.Batch)

			// 私信（全部静态段，放在 :id 之前）
			priv := msg.Group("/private")
			{
				priv.GET("/conversations", h.PrivateConversations)
				priv.GET("/conversations/:user_id/messages", h.PrivateHistory)
				priv.POST("/conversations/:user_id/read", h.PrivateConversationRead)
				priv.POST("/read-batch", h.PrivateReadBatch)
				priv.POST("/recall/:id", h.RecallPrivate)
				priv.GET("/blocks", h.Blocks)
				priv.POST("/block/:user_id", h.BlockUser)
				priv.DELETE("/block/:user_id", h.UnblockUser)
				priv.POST("/:user_id", h.SendPrivate)
			}

			// 列表（空路径 = /message）
			msg.GET("", h.List)

			// 参数段最后
			msg.GET("/:id", h.Detail)
			msg.PATCH("/:id", middleware.RequirePermissions("message:manage"), h.Update)
			msg.DELETE("/:id", middleware.RequirePermissions("message:manage", "message:manage"), h.Remove)
			msg.POST("/:id/read", h.MarkRead)
		}
	}
}

// presenceAdapter 把 service 的在线状态服务适配成 ws.MsgPresenceHook。
//
// 这层适配的存在意义：ws 包不 import service（避免与 service→ws 的常量依赖成环），
// 只依赖自己的 MsgPresenceHook 接口。
type presenceAdapter struct {
	svc *service.MessagePresenceService
}

// Connected 见 ws.MsgPresenceHook。
func (a presenceAdapter) Connected(userID, socketID, deviceID string) (bool, ws.UserStatusPayload) {
	if a.svc == nil {
		return false, ws.UserStatusPayload{UserID: userID, IsOnline: true}
	}
	return a.svc.HandleConnected(userID, socketID, deviceID)
}

// Disconnected 见 ws.MsgPresenceHook。
func (a presenceAdapter) Disconnected(socketID string) (bool, string, ws.UserStatusPayload) {
	if a.svc == nil {
		return false, "", ws.UserStatusPayload{}
	}
	return a.svc.HandleDisconnected(socketID)
}

// Touch 见 ws.MsgPresenceHook。
func (a presenceAdapter) Touch(userID, deviceID string) {
	if a.svc == nil {
		return
	}
	a.svc.Touch(userID, deviceID)
}

// Presence 见 ws.MsgPresenceHook。
func (a presenceAdapter) Presence(userID string) ws.UserStatusPayload {
	if a.svc == nil {
		return ws.UserStatusPayload{UserID: userID}
	}
	return a.svc.Presence(userID)
}
