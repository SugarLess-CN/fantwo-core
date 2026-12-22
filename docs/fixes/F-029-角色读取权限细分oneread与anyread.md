# F-029 角色读取权限细分：role:read → role:oneread + role:anyread

- 日期：2026-12-22
- 需求（用户）：`role:read` 改成两个权限点：
  - `role:oneread` —— 普通用户读**自己所属角色**，每个用户默认都有；
  - `role:anyread` —— 管理员额外赋予，可读**所有用户**的 role。

## 为什么

原来只有一个 `role:read`，语义含糊：

- 管理端的「读全部角色」（`GET /role`、`/role/list`、`/role/active`）要它；
- 普通用户读「自己的角色」（前端个人页/文章页要拿 `GET /role/{id}` 的
  `permissions` 判断有没有 `article:manage` 等）也需要它。

一个权限点没法同时表达这两种语义：给普通用户 `role:read` 就泄露全部角色；
不给就 403，个人页面拿不到自己的权限。

## 改动

### 权限种子（`internal/service/role_service.go`）

- `DefaultPermissionSeeds`：删 `role:read`，新增
  `role:oneread`（查看自己角色的权限，普通用户默认拥有）+
  `role:anyread`（查看任意角色的权限，管理员）。
- `DefaultUserRolePermissions`：追加 `role:oneread`（每个普通用户默认拥有）。
  `role:anyread` 不在其中 —— 只能由管理员额外赋予。
- 新增 `RoleService.UserHasRole(ctx, userID, roleID)`：判断用户是否挂着该角色
  （只算启用中的角色），供 `role:oneread` 的归属校验用。

### 路由（`internal/router/user_routes.go`）

| 端点 | 权限 |
|---|---|
| `GET /role`、`/role/list`、`/role/active`（及 `/admin/roles` 别名） | `role:anyread` |
| `GET /role/{id}`、`GET /role/{id}/menus`（及别名） | `role:oneread` **或** `role:anyread`，再由 handler 判归属 |

定义 `canRoleOneRead = RequireAnyPermission("role:oneread", "role:anyread")`、
`canRoleAnyRead = RequireAnyPermission("role:anyread")`。

### Handler（`internal/handler/role.go`）

- `FindOne` / `Menus` 先调 `roleReadAllowed(c, roleID)`：
  - 有 `role:anyread` → 放行（管理员读任意角色）；
  - 否则必须有 `role:oneread` 且 `RoleService.UserHasRole(uid, roleID)` 为真
    （只能读自己所属的角色）；
  - 都不满足 → `403 ErrNoPermission`。
- 权限来源优先取**实时权限**（`middleware.PermissionSource.Permissions`，DB + 5s 缓存），
  未接入时回落到 JWT claims 快照（与 `RequireAnyPermission` 同源）。
- `List/ListPaged/Active` 的 handler 不变（中间件已收紧为 `role:anyread`）。

### 数据迁移（`migrations/migrate_user.go::dropLegacyRoleReadPermission`）

在 `MigrateUser` 末尾调用：

1. 用 `Unscoped()` 查 `permission.name = 'role:read'`（连**软删行**一起找）；
2. 删 `role_permissions` 里它的关联；
3. `Unscoped().Delete` **硬删**该权限点行 —— `Permission` 嵌 `BaseModel`（软删），
   软删会让这行继续占着 `idx_permission_name` 唯一索引，将来重建同名权限点会
   撞 23505（与 T-54 上传唯一索引同类问题）；废弃权限点本就该彻底移除。

两个新权限点由 `InitRBAC` 在启动时补种：super-admin 自动拿全权限（含 anyread），
普通 `user` 角色自动补齐 `role:oneread`。

## 验证（本地真机）

- 迁移后本地 `permission` 表 role 权限点：`role:anyread / role:create / role:delete /
  role:oneread / role:update`，**`role:read` 已被硬删**；
  - `user` 角色权限：仅 `role:oneread`
  - `super-admin`：`role:oneread` + `role:anyread` + create/update/delete
- 真机权限矩阵（本地服务 4770，`test_user` / `test_admin`）**7/7**：
  ```
  ✅ 普通用户 GET /role 列表 → 403
  ✅ 管理员 GET /role 列表 → 200
  ✅ 普通用户 GET /role/{自己的角色} → 200
  ✅ 普通用户 GET /role/{别人的角色} → 403
  ✅ 管理员 GET /role/{任意角色} → 200
  ✅ 普通用户 GET /role/list → 403
  ✅ 普通用户 GET /role/active → 403
  ```
- 路由断言测试 `internal/router/role_read_permission_test.go`（4 个）：
  不再引用 `role:read`、列表类只认 `role:anyread`、详情/菜单走 `canRoleOneRead`、
  `canRoleOneRead` 同时接受 oneread/anyread。
- 全量 `go test ./... -count=1` 19 包全绿。

## 遗留

- 如果有自建角色以前被单独授予过 `role:read`（并非 super-admin），迁移后它们**没有**
  `role:anyread`（需管理员在后台重新赋权）；`user` 角色由 `InitRBAC` 补上 `role:oneread`。
  线上目前只有 super-admin 持有过 `role:read`，不受影响。
- `GET /role/{id}` 对「不属于自己的角色」返回 403（与无权一致），不暴露其是否存在。
