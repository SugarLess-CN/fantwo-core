# 总结报告存档（reports）

**本目录专门存档本项目的阶段性总结报告。每完成一次改动（一轮验收通过），就必须新增一份编号报告；不得只在对话里口头汇报。**

- 与 `docs/` 的分工：`docs/` 存**正式交付文档**（功能清单、API 清单、选型、联调报告）；`reports/` 存**过程性总结汇报**（这轮改了什么、功能有什么变化、证据是什么）。两份东西不混放。
- 目录位置：工作区根目录下，与 `docs/` 平级。

## 报告机制（硬规则）

1. **触发条件**：一轮改动 `go build` + `go vet` + `go test` 全绿，并完成真机验收后，立即新增一份报告。
2. **命名**：`<两位序号>-T<任务号>-<主题>.md`，例如 `01-T34a-配置常量与种子.md`。序号只增不改，不复用、不跳号。
3. **必含小节**（缺一节即视为报告未完成）：
   - `## 一、本轮改了什么` —— 逐文件、逐函数、行号区间，写清「改前 → 改后」
   - `## 二、功能变化（对用户/前端/运维可见）` —— 行为差异，含「改前是什么行为、现在是什么行为」
   - `## 三、配置项清单` —— key、类型、默认值、分组、是否公开、是否敏感打码
   - `## 四、验证证据` —— **真实命令与真实输出**，不许写「已验证」「已通过」这类无证据描述
   - `## 五、遗留与风险` —— 没做的、有延迟生效的、有兼容性影响的，逐条列
4. **禁止**：只写「已完成」「已优化」；把计划当结果写；用形容词代替数字和输出。

## 报告索引

| 序号 | 文件 | 对应任务 | 状态 |
|---|---|---|---|
| 01 | `01-T34a-配置常量与种子.md` | T-34a 常量 + 种子（14 key / 14 种子） | ✅ 2026-11-22 |
| 02 | `02-T34a2-敏感key唯一来源.md` | T-34a2 打码判定函数 + 不变量测试 | ✅ 2026-11-22 |
| 03 | `03-T34b-上传存储配置DB优先.md` | T-34b 上传/存储 DB 优先（含真机改 DB 生效验证） | ✅ 2026-11-22 |
| 04 | `04-T34c-配置敏感项打码.md` | T-34c 敏感项打码 | ✅ 2026-11-22 |
| 05 | `05-T34d-搜索配置DB优先与ES客户端惰性重建.md` | T-34d ES 配置 DB 优先 + client 签名惰性重建 | ✅ 2026-11-23 |
| 06 | `06-T34e-真机验收.md` | T-34e 真机端到端验收（12 项全过） | ✅ 2026-11-23 |
| 07 | `07-配置迁移全貌-env对照与数据库现状.md` | T-34f 审核 key 补齐 + env 前后对照 + DB 56 条全表 | ✅ 2026-11-23 |
| 08 | `08-i18n全站响应国际化.md` | 响应契约重构 {data,message,status_code} + 179 i18n key + 254 处中文清零 | ✅ 2026-11-24 |
| 09 | `09-T37-第三方登录SDK与接入.md` | T-37 SDK 三家 + 接入 auth-user 域 + service 层测试 + docs/15 + swagger | ✅ 2026-11-25 |
| 10 | `10-开发工作流固化.md` | 七步开发工作流（docs/16）+ AGENTS 变更记录下分（docs/17）+ 尺寸治理 29.6→21.1 KB | ✅ 2026-11-25 |
| 11 | `11-picartgo-接口测试报告.md` | T-39 接口系统性实测：10 条逻辑链 / 86 个接口 / 129 条日志；**发现 P0×2 全部已修**（登出 token 黑名单绕过 `27f06e8`；`PATCH /user/:id` 越权写）+ P1×4 + P2×5 + P3×2；配套流水 `api-test-log.md`、规范 `api-test-spec.md` | ✅ 2026-11-25 |
| 12 | `12-DTO全覆盖收口.md` | T-40 DTO 全覆盖收口：8 批并行，`data` 未具名 **223（70%）→ 3（0%）**、`definitions` 6→**260**（`dto.*` 256）、契约漂移 30→0、真机 null 归零；dto **17 文件 / 287 类型 / 1468 字段**。**独立复核查出 3 处与「已清零」不一致**（指针形态漂移 3 处、`data.list` 未具名 2 条、`ArticleDto.Content` omitempty 待决策）→ 均转 todo | ✅ 2026-11-25 |
| 13 | [T37f OAuth 收尾：state 错误码 + SDK 独立化 + 三层测试](13-T37f-OAuth收尾.md) | A 修 state 不可区分（20031）/ B oauthkit 搬 pkg 独立化 / C 三层测试 | 2026-11-25 |
| 14 | [T-39 JS→Go 字段补齐](14-T39-JS到Go字段补齐.md) | 前端交接单 A~E 五段逐项核对：`UserDto.config`、`UpdateUserConfigRequest` 5→**24** 字段、`RegisterRequest` +邀请码/验证码、`UpdateContactRequest` **补验证码校验**（原可无码改邮箱=账号接管）、9 类接口补查询参数、**4 处** camelCase query 改正名；新建 `cmp-js-go-fields.py` / `verify-t39.py`（22 项） | 2026-11-27 |
| 15 | [T-40 QQ 官方机器人：发邀请码 + 后台对话](15-T40-QQ机器人.md) | 独立 SDK `pkg/qqbot`（13 文件 / 32 用例 / 零第三方依赖）+ 业务侧 12 端点 + **发件池状态机**（窗口过期 `DEFERRED` 留池等激活）。**官方签名锚点端到端逐字匹配**。审出并修复 6 处（含官方 DEMO 不可复现、`40034122` 语义矛盾、群消息 openid 字段错、业务侧零测试） | 2026-11-27 |
| 16 | [T-40 交接单第三版 9 项字段补齐](16-T40-交接单字段补齐.md) | 前端交接单 §二 的 9 项缺口全补齐（评论内嵌 article/parent、用户/列表 is_followed、装扮归属、浏览历史 id、评论 sort_by、read-all type、登录 brief certification）；`verify-t40.py` **19 过 0 败**。**修 4 处**：`deleted_at IS NULL` 恒不匹配（装扮恒空）、`/user/{id}` 恢复公开+敏感字段收紧、装扮 key 改大写（原 JS 依据）、AuthorBriefDto 接线。**顺带消灭评论 N+1**（20 条 40+→7 SQL） | 2026-11-28 |
| 17 | [注册即登录：返回 token](17-注册返回token.md) | `POST /user/register` 的 `data` 从 `UserDto` 改为 `LoginResultDto`（内嵌 UserDto，+token/refresh_token/config/certification/equipped_decorations）；注册与登录字段集实测 **32/32 完全一致**；`device-id` 改为必填（与登录同口径 20016） | 2026-11-28 |
| 18 | [nick_id 用户展示号码](18-nick_id用户展示号码.md) | 新增 `user.nick_id`（bigint 自增、从 10001 起、普通索引非唯一）；对外 5 个 DTO 各输出 `nick_id`+`nick_id_str` 防 JS 精度丢失；2 个配置开关（allow_modify / allow_duplicate）；兼容脚本 `scripts/backfill-nick-id.sql` 处理「与已占号冲突」和「新注册撞存量」两个陷阱 | 2026-11-28 |
| 19 | [T-42d 私信列表包装三字段并存 + Socket 事件契约](19-T42d-私信列表包装与socket契约.md) | 三个私信列表 DTO 加 `list`（保留 `data`，同一份切片，非破坏性过渡）；`page`/`limit` 注解 `int→integer`；**新增 `docs/32-socket事件契约.md`（498 行）—— 15 个服务端事件全部真机抓帧实证，非 REST 反推**。`verify-t42d.py` **78 过 0 败**；`ws-probe-t42d.py` 覆盖 16 个客户端事件 | 2026-11-28 |
| 20 | [T-42 交接单第四版补齐](20-T42-交接单第四版补齐.md) | 前端交接单 backend-api-gaps.md 全量落地：转换器三根因（requestBody 0→120、multipart 3、paths 248/322→260/334）+ 内容域 5 组 enum 与 3 处实现修正 + message_args 全链路 + 私信三字段过渡 + docs/32 socket 契约（真机抓帧）。`verify-t42.py` **29/0** | 2026-11-28 |
| 21 | [T-43 全站缩略图字段](21-T43-全站缩略图字段.md) | 所有返回图片的字段加四档缩略图对象（thumb/small/medium/large）。新增 `dto.ThumbnailsDto` + `service.ThumbnailResolver`（批量 IN 查询、分批 500、失败静默降级）+ 表达式索引 `idx_uploads_path_norm`。**踩坑**：正则里的 `?` 被 GORM 当占位符，参数塞进 SQL 字符串导致解析静默全失败（编译过、单测过，真机才暴露）。7 个域真机验证 | 2026-12-02 |
| 22 | [T-44 作者独立模型](22-T44-作者独立模型.md) | 用户指定以 user 为基础重新设计 author 模型、去敏感。新增 `dto.AuthorDto`（16 字段，零 email/phone/address/wallet/roles/config）替换 `*UserDto`；`service.AuthorBrief` **去掉 model.User 嵌入**改白名单字段（编译期门禁）+ 唯一搬运点 `authorBrief()`。顺带查清 `equipped_decorations` 为空是**孤儿数据**（作者用户行不存在），非填充 bug | 2026-12-02 |
| 23 | [孤儿用户数据清理](23-孤儿用户数据清理.md) | 清除指向不存在 user 的残留：12 个孤儿 id / 删 78 行 / 5 行 uploads 置 NULL。先 CSV 备份（`tmp/orphan-backup/`）再按叶子→根顺序删。全量复检 49 个关系列 = 0；接口从「部分文章 author 为空」变为全部可解析。线上库本来就干净（0 孤儿）。**未加外键约束，根治需拍板** | 2026-12-02 |
| 24 | [T-45 认证身份类型体系](24-T45-认证身份类型体系.md) | 用户指定身份有多种（创作者/观测者/审核员/评论家/…）且会持续增加 → **类型做成 `certification_type` 表不写死代码**（幂等种子 5 种）。新增公开端点 `GET /user/certification/types`；申请校验从硬编码两值改为查表，新增 20032（身份已停用）/20033（缺材料）；`CertificationDto`/`CertificationBriefDto`/作者角标全带 `type_name`。顺带修审核入参注解（pass→status） | 2026-12-02 |
| 25 | [T-46 水印改造](25-T46-水印改造.md) | 水印改为 **type(1=全屏平铺 / 2=九宫格单点) + location(1-9)** 双形态；绘制从手写 font.Drawer **换成第三方 `fogleman/gg`**（MIT，变换栈+锚点文字）。踩两坑：`gg.DrawStringAnchored` 的 ay 语义把基线推出画布（水印消失）、字体子集缺 `©®™`（重做子集）。配色改白描边+深主体以适配浅底 | 2026-12-02 |
| 26 | [T-47 文章合集导航](26-T47-文章合集导航.md) | 文章详情/列表补 `collection`：所属作者合集 + current(index/sort) + navigation(prev/next 的 id/标题/封面)。语义对齐原仓库（只认作者本人合集、多合集取最新、导航只含已发布、sort ASC 阅读顺序、首末篇 omitempty）。整页固定 3 次查询无 N+1。顺带修 collections/collection_items 的 id 列 char(36)→varchar(36)（短 ID 空格填充隐患） | 2026-12-04 |
| 27 | [T-48 用户详情公开配置](27-T48-用户详情公开配置.md) | `/user/{id}` 改为对所有人返回 `config`，但只含 11 字段（6 个 hide_* + remark + watermark_enabled + id/user_id/updated_at），**去掉佣金与通知偏好**。新增 UserPublicConfigDto + UserPublicDto（内嵌 UserDto 并遮蔽 config 键，login/profile 的完整 28 字段不受影响）。三视角真机 + 真值透传 + 线上验证 + Apifox schema:+2 | 2026-12-04 |
| 28 | [T-49 正文提取图片兜底](28-T49-正文提取图片兜底.md) | `article.images` 与 `comment.article.images` 为空时从 content 的 `<img>` 提取（**兜底不覆盖**作者上传的图）。新增 CommentArticleBriefDto.Images 字段 + FindBriefByIDs 补 images/content 列。支持三种引号/懒加载 data-src/HTML 实体，跳过 data URI 与占位图，去重保序。**外链原样保留**（修了 stripToRelPath 把外站图本地化成 404 的坑，两处：contentImagesOf 分流 + attachImages 跳过）。线上 4 篇真实文章验证 3/2/1/3 张 | 2026-12-08 |
| 29 | [T-50 水印字体与等比缩放](29-T50-水印字体与等比缩放.md) | 字体定稿**小赖 Kosefont**（OFL，圆润手写）；实心字→**中空粗轮廓**、轮廓**纯白无黑边**；默认改**全屏平铺**。字号去掉 clamp[14,72] 改**严格 3.5% 等比**（200~6000px 恒定），轮廓宽度随字号等比。**性能重构「先做单元再平铺」+ 圆周取样**：3000px 从 20.1s（网关 524 超时）→ **2.18s**，本地 176ms（114×）。3 个回归单测含反向验证 | 2026-12-10 |
| 30 | [T-51 用户推荐接口](30-T51-用户推荐接口.md) | 两个 **NoAuth** 端点 `/user/recommend/recent`（硬上限 **100**，代码常量三层夹取，配置写9999+客户端要9999仍只给100）与 `/user/recommend/random`（**防刷** 每身份每小时N次，超限429/10006；登录按user_id换IP逃不掉、游客按IP）。新增 ConfigGroupUser + 4 个后台可调配置。限流选 **redis_rate/v10**（零新增传递依赖）。排除封禁/注销/软删，无敏感字段。顺带修公开端点 security 误标 BearerAuth | 2026-12-10 |
| 31 | [T-53 请求级水印覆盖](31-T53-请求级水印覆盖.md) | `POST /upload/file` 新增表单字段 `watermark`（JSON）：单次上传可指定 enabled/type/location/text/opacity/font_size，**没传的字段沿用后台默认**（全指针区分「没说」与「false」）。两条硬约束：avatar 一律不打、后台全局关闭时覆盖无法强开。去重键与文件名都进水印签名（同图不同参数=不同产物）。踩到三坑：jsonb 列写空串 22P02 / 文件名不带签名导致互相覆盖（接口全绿、靠看图发现）/ 索引与查询 COALESCE 口径不一致 | 2026-12-12 |
| 32 | [T-54 上传删除与查看权限](32-T54-上传删除与查看权限.md) | 查看接口已有（列表 + 详情）。删除原只对管理员开放，现放开给上传者本人：普通用户只能删/看自己的（403/404），管理员可删/看任意；归属校验在事务内锁行。**修掉「图片无法删除」真 bug**：目录穿越防护写反（`HasPrefix("uploads\…", "./uploads")` 恒 false），本地文件从未被删；且只删主文件，留 5 个孤儿 —— 现精确识别主图/原图备份/全部缩略图并避免误删同前缀的另一张图与 `-wm` 独立产物。唯一索引改部分索引 `WHERE deleted_at=0`（删过的图此前再传必 500）。判据统一为 upload:delete（原 upload:list 从不存在；upload:info 普通用户默认有，会导致越权）。**先本地 16 项矩阵 + 物理文件 + 11 单测，再上线 8/8** | 2026-12-12 |

## 当前任务线：配置迁移到 DB

把 env 里「运行期可调整」的配置迁到 DB `config` 表，让后台可管理、改完**不重启**即生效。

**不迁项（已决策，勿再议）**

| 项 | 原因 |
|---|---|
| `storage.driver` | minio client 在启动期初始化，改了必须重启，不属于「运行期可调」 |
| **S3 七项**（endpoint / bucket / region / access_key / secret_key / use_ssl / force_path_style） | 同上，绑 minio client 生命周期。**不写种子**：库里留一条永不生效的假配置比不迁更危险（运维改了以为生效，实际对象仍写旧桶）。key 常量保留作预留，将来做「签名变化 → 惰性重建 client」时启用 |
| ES 连接池参数（超时、并发数） | 客户端内部状态，无 DB 语义，不进 config 表 |
| `sensitive_words` 明文返回（管理端） | 敏感词管理端点本就要明文，不参与打码；但 `/config/public` 必须剔除 |

**已决策项（用户裁定，2026-11-22）**

| 决策 | 结论 |
|---|---|
| `configCacheTTL`（Redis 配置缓存 10 分钟） | **不收窄**。走后台 API 改配置会立即 invalidate；用 SQL 直改库最多等 10 分钟才生效，接受此代价 |
| `upload_compression_enabled` | **必须真生效**：控制「是否压缩 + 是否生成缩略图」，水印开关独立。对齐原 `upload.service.ts:332-373` 语义，不做纯展示项 |
| 启动期配置 key（S3 七项 + `storage_driver`） | 管理端 `POST /config` / `PATCH` 不得创建或改写，避免手工造出假配置 |
| 新增配置项入库 | 已直接补进 `fantwo_core` 库，42 条与 `DefaultConfigSeeds()` 逐字一致（SQL：`tmp/add_config_seeds.sql`，幂等 `ON CONFLICT (key) DO NOTHING`） |