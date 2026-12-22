// 用户域实体迁移清单（T-05b）。
//
// 约定见 migrate.go：每域一个 MigrateXxx 文件，只在本文件维护本域实体列表，
// 由 Run 统一依序调用，避免并行成员同时改同一个实体切片。
package migrations

import (
	"github.com/SugarLess-CN/fantwo-core/internal/model"
	"gorm.io/gorm"
)

// MigrateUser 用户域 / RBAC / 钱包流水建表。
//
// 顺序说明：先 Role/Permission（user_roles、role_permissions 的 join 表由
// many2many 自动创建，需两端表先存在），再 User 及其附属表。
func MigrateUser(db *gorm.DB) error {
	if err := db.AutoMigrate(
		// RBAC
		&model.Permission{},
		&model.Role{},
		&model.RolePermission{},
		&model.RoleMenu{},
		// 用户主体与附属
		&model.User{},
		&model.UserProfile{},
		&model.UserDevice{},
		&model.UserSignIn{},
		&model.UserBlock{},
		&model.UserFollowing{},
		&model.UserCertification{},
		// 认证身份类型（2026-12-02）：身份有很多种且会持续增加 → 做成表而非代码常量
		&model.CertificationType{},
		&model.AccountDeletion{},
		// 第三方账号绑定（T-37）：独立表而非 user 表加列 —— 同一平台 web/app 渠道
		// 产生不同 openid，单表列存不下；(provider, openid) 复合唯一索引表达平台内唯一。
		&model.UserOAuthBinding{},
		// 钱包流水
		&model.WalletTransaction{},
	); err != nil {
		return err
	}
	// 认证身份类型种子（幂等：只补缺失的 code，不覆盖后台已改的行）
	if err := ensureCertificationTypeSeeds(db); err != nil {
		return err
	}
	// user.nick_id 的取值序列与存量回填（必须晚于 AutoMigrate —— 列要先存在）。
	return ensureNickIDSequence(db)
}

// ensureNickIDSequence 为 user.nick_id 建立取值序列并回填存量。
//
// # 为什么用 PostgreSQL SEQUENCE 而不是 max(nick_id)+1
//
// nick_id 是「对外号码」，要求**绝不重复发放**（虽然业务上允许重名，但发号本身不该撞）。
// `SELECT max(nick_id)+1` 在并发注册下会读到同一个 max → 两个用户拿到同一个号。
// SEQUENCE 的 nextval 是原子且不依赖事务隔离级别，是唯一正确做法。
//
// # 为什么从 10000 起
//
// 用户 2026-11-28 指定。前面的号段（0-9999）留作保留号/测试号，不发给真实用户。
//
// # 幂等性
//
// 全部语句带 IF NOT EXISTS / WHERE nick_id IS NULL，重复启动不会重号：
//
//	· 建序列：IF NOT EXISTS
//	· 回填：只填 NULL 的那些（新注册的已被注册流程赋值，不会再走这里）
//	· setval：只在「序列落后于已有最大值」时前推，绝不后退（后退会导致重号）
func ensureNickIDSequence(db *gorm.DB) error {
	// 仅 PostgreSQL 支持 SEQUENCE；其它方言（测试用的内存库等）直接跳过。
	if db.Dialector.Name() != "postgres" {
		return nil
	}

	// ① 建序列，**从 10001 起**（用户 2026-11-28 指定）。
	if err := db.Exec(`CREATE SEQUENCE IF NOT EXISTS user_nick_id_seq START WITH 10001`).Error; err != nil {
		return err
	}

	// ② 回填存量用户：**按 created_at 顺序**从 10001 起发号。
	//
	// 为什么用 ROW_NUMBER() 而不是 nextval：nextval 的发号顺序取决于语句内部
	// 扫描顺序，不保证等于注册时间。用户要求「按创建时间从 10001 开始」，
	// 所以显式排序后取号；发完再把序列前推（③），后续新注册接着往下发。
	// 同 created_at 时用 id 兜底排序，保证结果稳定可复现。
	if err := db.Exec(`
		WITH ranked AS (
			SELECT id, ROW_NUMBER() OVER (ORDER BY created_at, id) + 10000 AS new_nick_id
			FROM "user" WHERE nick_id IS NULL
		)
		UPDATE "user" u SET nick_id = r.new_nick_id
		FROM ranked r WHERE u.id = r.id
	`).Error; err != nil {
		return err
	}

	// ③ 序列前推到 max(nick_id)：防止「回填时手工指定过大值」之后新号撞车。
	//    GREATEST 保证不会把序列调小（调小 = 发已发过的号）。
	if err := db.Exec(`
		SELECT setval(
			'user_nick_id_seq',
			GREATEST(
				(SELECT COALESCE(MAX(nick_id), 9999) FROM "user"),
				(SELECT last_value FROM user_nick_id_seq)
			)
		)
	`).Error; err != nil {
		return err
	}

	// ④ 索引：搜索与展示都按 nick_id 查，但**不能唯一**（用户可改成重名号）。
	//    写在 AutoMigrate 之后是因为 gorm 的 index tag 已声明 idx_user_nick_id，
	//    这里只是确保老库也有（AutoMigrate 对已存在表会补索引，此句为双保险）。
	if err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_user_nick_id ON "user" (nick_id)`).Error; err != nil {
		return err
	}
	// ⑤ 权限点拆分迁移：role:read → role:oneread + role:anyread（2026-12-22）。
	//    旧权限点及其角色分配一起清掉；两个新权限点由 InitRBAC 在启动时补种
	//    （super-admin 拿全权限、普通 user 角色补齐 role:oneread）。
	return dropLegacyRoleReadPermission(db)
}

// dropLegacyRoleReadPermission 删除已拆分掉的旧权限点 role:read 及其角色关联。
//
// 背景（2026-12-22 用户要求）：原 role:read 语义含糊 —— 既被管理端当「读全部角色」，
// 又被普通用户需要「读自己的角色」。拆成：
//   - role:oneread 普通用户默认拥有（读自己所属角色）
//   - role:anyread 管理员额外赋予（读任意角色）
//
// 旧 role:read 不再被任何路由使用，留着会让「谁有这个权限」误导运维，故删除。
// 幂等：没有该权限点时什么都不做。
func dropLegacyRoleReadPermission(db *gorm.DB) error {
	// Unscoped 查：要连**曾经被软删的旧行**一起找出来硬删（先前版本曾软删过 role:read，
	// 那一行仍占着 idx_permission_name 唯一键，不清理将来重建同名权限点会撞 23505）。
	var old model.Permission
	err := db.Unscoped().Where("name = ?", "role:read").First(&old).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil
		}
		return err
	}
	// 先删 join 表，再删权限点本身（避免留下悬空的 role_permissions）。
	if err := db.Exec("DELETE FROM role_permissions WHERE permission_id = ?", old.ID).Error; err != nil {
		return err
	}
	// 必须 Unscoped 硬删：Permission 嵌 BaseModel 有 deleted_at，软删会让这一行
	// 继续占着唯一索引 idx_permission_name（name 全量唯一）—— 将来若重建同名权限点
	// 会撞 23505（与 T-54 上传唯一索引那次同类问题）。废弃权限点本就该彻底移除。
	return db.Unscoped().Delete(&model.Permission{}, "id = ?", old.ID).Error
}

// ensureCertificationTypeSeeds 幂等写入内置认证身份类型。
//
// 只插入**缺失的 code**：后台已经改过的行（比如把「创作者」改名）不会被启动覆盖，
// 否则运维改一次、重启一次就被打回原形。
func ensureCertificationTypeSeeds(db *gorm.DB) error {
	if db == nil {
		return nil
	}
	var codes []string
	if err := db.Model(&model.CertificationType{}).Pluck("code", &codes).Error; err != nil {
		return err
	}
	exist := make(map[string]bool, len(codes))
	for _, c := range codes {
		exist[c] = true
	}
	for i := range model.CertificationTypeSeeds {
		seed := model.CertificationTypeSeeds[i]
		if exist[seed.Code] {
			continue
		}
		row := seed
		if err := db.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}
