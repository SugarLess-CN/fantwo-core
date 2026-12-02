// Package router 路由注册：全局前缀 /api/v1 + 健康检查端点。
//
// 对齐原仓库：全局路由前缀 api/v1（NestJS setGlobalPrefix），
// CORS 全开、gzip、请求日志、recovery 全局挂载；
// JWT 鉴权后续在业务路由组按原 guard 语义挂载（默认鉴权 + @NoAuth 例外）。
package router

import (
	"github.com/SugarLess-CN/fantwo-core/internal/config"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/jwtx"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/response"
	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/SugarLess-CN/fantwo-core/internal/middleware"
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"github.com/SugarLess-CN/fantwo-core/internal/pkg/errcode"
	"github.com/SugarLess-CN/fantwo-core/internal/repository"
	"github.com/SugarLess-CN/fantwo-core/internal/service"
)

// Option 路由依赖注入。
// DB 可为 nil（无数据库降级启动），各域路由需自行判空。
type Option struct {
	Signer *jwtx.Signer
	Logger *zap.Logger
	DB     *gorm.DB
	Cfg    *config.Config
	Redis  *redis.Client
}

// New 构建 gin 引擎并注册全部路由。
func New(opt Option) *gin.Engine {
	gin.SetMode(gin.ReleaseMode) // 默认 release；debug 由环境变量 GIN_MODE 覆盖
	r := gin.New()

	// 全局中间件（顺序对齐原仓库：日志 → recovery → gzip → CORS）
	r.Use(middleware.ZapLogger(opt.Logger))
	r.Use(middleware.ZapRecovery(opt.Logger))
	r.Use(gzip.Gzip(gzip.DefaultCompression))
	r.Use(middleware.CORS())
	// 实时权限来源：判定时从数据库读当前权限，而不是用 JWT 里的签发快照。
	// 这样管理员改完角色后，对方下一次请求就生效（不用重新登录）。
	// opt.DB 为 nil（降级/测试）时自动禁用，中间件回退到 JWT 快照。
	middleware.SetPermissionSource(r, middleware.NewPermissionSource(opt.DB, repository.NewRoleRepo(), opt.Logger))

	// 未注册路径：统一响应体，不再让 gin 返回裸文本 "404 page not found"。
	// 前端按 status_code / message 判逻辑，裸文本会让它拿不到任何字段。
	r.NoRoute(func(c *gin.Context) {
		response.Fail(c, errcode.ErrNotFound)
	})
	// 方法不对：同一路径注册了 GET 却用 POST 打进来 → 405。
	r.NoMethod(func(c *gin.Context) {
		response.Fail(c, errcode.ErrMethodNotAllowed)
	})

	// 进程级 upload_url 兜底（2026-12-02 用户指定：**所有**出口的图片路径都要拼接）。
	//
	// 很多视图组装是包级函数（toCategoryView / toTagView / toCollectionView 等），拿不到
	// service 的 cfg，normalizeUploadURL(cfg=nil) 会退化成相对路径。这里统一设置一次
	// 进程级兜底值，那些函数传 nil 也能拼出绝对地址。
	//
	// 必须在这里设而不是 service 包里调 infra.Default：Default 是 sync.Once，
	// 谁先调谁定 redis —— 此处 opt.Redis 可用，是正确的首次调用点。
	//
	// 注意：这是「启动快照」，运行期改 upload_url 配置对包级函数不生效（带 cfg 的
	// 调用点仍是实时的）。改配置后需重启 —— 已在 docs/08 生效时间表登记。
	if cfgSvc := infraConfigSvc(opt); cfgSvc != nil {
		service.SetUploadURLBase(cfgSvc.GetString(model.ConfigKeyUploadURL, ""))
		// 缩略图批量解析器：一次装配，内容域/用户域/消息域全部复用（2026-12-02）。
		service.SetDefaultThumbnailResolver(service.NewThumbnailResolver(opt.DB, cfgSvc))
	}

	// 健康检查（不走 /api/v1 前缀，便于探针直连）
	r.GET("/health", health)
	r.GET("/ping", ping)

	// Swagger UI（根路径 /swagger/*any；由 swagger.enabled 开关控制，生产勿开）
	RegisterSwaggerRoutes(r, opt.Cfg)

	// 业务 API：/api/v1
	v1 := r.Group("/api/v1")
	{
		// 根探测（对齐原 AppController.getHello，swagger 路径 "/"）
		v1.GET("", appHello)

		// 各业务域在此统一注册（见 registry.go；每域一行，勿交叉改动）
		RegisterAll(v1, r, opt)
		// 上传产物对外路径（/uploads/**，不带 /api/v1）—— 用户 2026-11-28 指定。
		// 必须拿 engine 才能挂根级路径，所以不进 RegisterAll。
		RegisterPublicUploads(r, opt)
	}

	return r
}

// appHello 根探测接口（对齐原 AppController_getHello）。
func appHello(c *gin.Context) {
	response.Success(c, gin.H{"hello": "PicArt API"})
}

// health / ping 的定义见 health.go（含依赖摘要、WS 连接数、队列统计）。
