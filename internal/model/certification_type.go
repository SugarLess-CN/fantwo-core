package model

// CertificationType 认证身份类型（2026-12-02 用户指定：身份有很多种）。
//
// 为什么做成**表**而不是代码常量：
// 用户明确说「创作者 / 观测者 / 审核员 / 评论家 / 等等等等」——「等等」意味着会持续增加。
// 写死在代码里，每加一种身份都要改代码 + 发版；做成配置表，后台加一行即可。
//
// 与原 NestJS 的关系：原仓库只有 OFFICIAL / CREATOR 两种写死的 enum，
// 这里**向后兼容**（种子含这两个 code），但把「有哪些身份」从代码搬到了数据。
type CertificationType struct {
	BaseModel
	// Code 稳定标识（大写），写进 user_certification.type。**创建后不应修改**：
	// 已有认证记录按它关联，改了会让历史数据失联。
	Code string `gorm:"column:code;type:varchar(32);uniqueIndex:uk_cert_type_code;not null" json:"code" example:"CREATOR"`
	// Name 展示名（中文），角标直接显示这个。
	Name string `gorm:"column:name;type:varchar(64);not null" json:"name" example:"创作者"`
	// Description 申请页的说明文字：这个身份代表什么。
	Description string `gorm:"column:description;type:text" json:"description" example:"持续产出高质量原创作品的作者"`
	// Icon 角标图标的相对路径（走 upload 域名拼接，与全站图片口径一致）。
	Icon string `gorm:"column:icon;type:varchar(500)" json:"icon"`
	// RequireMaterials 申请时是否必须提交材料（如作品链接、证明）。
	RequireMaterials bool `gorm:"column:require_materials;not null;default:false" json:"require_materials"`
	// Sort 排序（越小越靠前）。
	Sort int `gorm:"column:sort;not null;default:0" json:"sort"`
	// Enabled 是否开放申请。false 时不出现在公开列表、也不允许提交申请
	// （已持有该身份的用户不受影响，撤销走 REVOKED）。
	Enabled bool `gorm:"column:enabled;not null;default:true" json:"enabled"`
}

// TableName 表名。
func (CertificationType) TableName() string { return "certification_type" }

// CertificationTypeSeeds 内置身份类型种子（幂等插入，不覆盖后台已改的行）。
//
// 前两个对应原仓库的 OFFICIAL / CREATOR（保持 code 不变，历史数据可用）；
// 其余按用户 2026-12-02 列举补齐。新增身份**加一行种子即可**，不需要改代码。
var CertificationTypeSeeds = []CertificationType{
	{Code: "OFFICIAL", Name: "官方", Description: "平台官方账号，代表站点发声", Sort: 10, Enabled: true},
	{Code: "CREATOR", Name: "创作者", Description: "持续产出高质量原创作品的作者", Sort: 20, Enabled: true},
	{Code: "OBSERVER", Name: "观测者", Description: "长期关注社区、提供深度观察与记录的用户", Sort: 30, Enabled: true},
	{Code: "CRITIC", Name: "评论家", Description: "在评论区持续产出有价值点评的用户", Sort: 40, Enabled: true},
	{Code: "REVIEWER", Name: "审核员", Description: "参与社区内容评审的志愿审核身份", Sort: 50, Enabled: true},
}
