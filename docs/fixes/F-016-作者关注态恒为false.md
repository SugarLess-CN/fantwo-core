# F-016 — 文章/评论作者 `is_followed` 恒为 false

| 项 | 内容 |
|---|---|
| 编号 | F-016 |
| 发现日期 | 2026-12-02 |
| 报告人 | 用户（关注后文章列表 `author.is_followed` 仍为 false） |
| 影响范围 | `GET /article`、`GET /article/{id}`、`GET /article/search`、`GET /comment/*` 等一切内嵌 `author` 的接口 |
| 严重度 | 高（关注功能在内容流上完全失效 —— 前端按钮永不翻转） |
| 修复提交 | `见本轮 commit` |

---

## 一、现象

用户关注某人后，`GET /article` 返回的 `author.is_followed` 仍然恒为 `false`：

```json
{
  "author": {
    "id": "78921a9f-af75-4094-b298-caafdcceae65",
    "username": "maplene",
    "is_followed": false      ← 实际已关注，仍为 false
  }
}
```

而用户域自身的接口（`GET /user/{id}/followings`）关注态是正常的 ——
说明**关注关系确实落库了**，问题在内容流的组装路径上。

## 二、复现步骤

```bash
# ① test_admin 登录，看文章列表 → maplene 的文章
curl "$B/article?limit=50" -H "Authorization: Bearer $T" | jq '.data.list[].author | select(.username=="maplene")'
#   { "username": "maplene", "is_followed": false }

# ② 关注
curl -X POST "$B/user/78921a9f-.../follow" -H "Authorization: Bearer $T"
#   {"status_code":0,"data":{"following":true,"changed":true}}

# ③ 再查同一接口
curl "$B/article?limit=50" -H "Authorization: Bearer $T" | jq '.data.list[].author | select(.username=="maplene")'
#   { "username": "maplene", "is_followed": false }   ← 仍然 false
```

## 三、根因

`AuthorBrief.IsFollowed` **只有字段声明，全仓零赋值点**：

```
internal/service/article_dto.go:103    IsFollowed bool          ← 声明
internal/service/article_dto.go:162    IsFollowed: a.IsFollowed ← 透传给 dto
```

`authorBriefDto` 把 `AuthorBrief.IsFollowed` 原样搬到 `dto.AuthorDto.IsFollowed`，
但 **`AuthorBrief.IsFollowed` 从来没有任何代码写过它** —— 所以永远是零值 `false`。

`UserAuthorResolver.ResolveAuthors` 只填了 `EquippedDecorations`，没碰 `IsFollowed`：

```go
// 修复前
brief := authorBrief(u)
if d, ok := decos[u.ID]; ok {
    brief.EquippedDecorations = d
}
out[u.ID] = brief          // IsFollowed 保持 false
```

**这是「声明了但没接线」的典型**：DTO 有字段、序列化正常、类型正确，
swagger 也如实输出 `is_followed: boolean` —— 一切看起来都对，
唯独值是常量。编译器不会报，单测不连库也不会发现。

与 `equipped_decorations`（2026-12-02 已修）是**同一类缺陷**，出现在同一处代码。

### 为什么不是「关注没写进库」

`Post /user/{id}/follow` 返回 `{"following":true,"changed":true}`，且
`GET /user/{id}/followings` 能看到对方 —— 关注关系是好的。
`attachListContext`（用户列表）走的是另一条路径，那里确实填了 `IsFollowed`：

```go
// internal/service/user_service.go:573（用户列表路径，正确的）
v.IsFollowed = ok && v.ID != actor.UserID
```

**只有内容流的作者路径漏了** —— 两条路径各写一套，其中一套漏了。

## 四、修复方案

### 4.1 批量查询关注态（新增 repository 方法）

```go
// internal/repository/user.go
// FollowingSet 批量判断 followerID 是否关注了 targetIDs 里的每一个。
func (r *UserRepo) FollowingSet(db *gorm.DB, followerID string, targetIDs []string) (map[string]bool, error) {
    out := make(map[string]bool, len(targetIDs))
    if followerID == "" || len(targetIDs) == 0 {
        return out, nil
    }
    var ids []string
    err := db.Model(&model.UserFollowing{}).
        Where("follower_id = ? AND following_id IN ?", followerID, targetIDs).
        Pluck("following_id", &ids).Error
    ...
}
```

**为什么不用现成的 `IsFollowing` 逐条查**：文章列表一页 20 个作者 → 20 次 SQL（N+1）。
一次 `WHERE following_id IN (...)` 拿回集合，内存判定。

### 4.2 把「谁在看」传进作者解析

`ResolveAuthors` 原签名只有 `userIDs`，不知道访客是谁 —— 这是漏接线的**根本原因**：
函数拿不到 viewer，就没法算关注态。

```go
// 接口签名变更
ResolveAuthors(ctx context.Context, userIDs []string, viewerID string) (map[string]AuthorBrief, error)
```

调用点（2 处，都是本来就持有 actor 的地方）：

| 位置 | 传入 |
|---|---|
| `article_view.go:85`（BuildViews） | `actor.UserID` |
| `comment.go:876`（resolveAuthorMap） | 新增 `viewerID` 参数，由 `rc.actor.UserID` / `actor.UserID` 传入 |

### 4.3 填充逻辑

```go
followSet := map[string]bool{}
if viewerID != "" {                       // 未登录直接跳过，全部保持 false
    if fs, err := r.d.Users.FollowingSet(r.d.DB, viewerID, uniq); err == nil {
        followSet = fs
    } else {
        r.d.Logger.Warn("批量查询关注态失败: " + err.Error())
    }
}
for i := range users {
    u := &users[i]
    brief := authorBrief(u)
    ...
    brief.IsFollowed = followSet[u.ID] && u.ID != viewerID   // 不关注自己
    out[u.ID] = brief
}
```

两个边界：

- **未登录**：`viewerID == ""` → 不查库，全部 false（语义正确，也省一次 SQL）
- **自己看自己**：`u.ID != viewerID` 保证不出现「关注自己」

### 4.4 否决的备选

| 方案 | 否决原因 |
|---|---|
| 在 `authorBriefDto`（DTO 层）查关注态 | DTO 组装是纯函数，没有 db；放进去就要给每处调用传 db，且无法批量 |
| 复用 `attachListContext` | 那是用户列表的方法，挂在 `UserService` 上；内容域不该依赖用户服务的列表逻辑 |
| 前端自己拼（拿 author_ids 再调 `/user/{id}/followings`） | 多一次往返 + 前端要自己做集合运算，且一页 20 作者要 20 次请求 |

## 五、验证

### 5.1 七个场景（真机）

| # | 场景 | 期望 | 实测 |
|---|---|---|---|
| ① | 未关注 | false | `is_followed = False` ✅ |
| ② | 关注后（同一接口重查） | true | `is_followed = True` ✅ |
| ③ | 取消关注后 | false | `is_followed = False` ✅ |
| ④ | 自己看自己的文章 | false | `is_followed = False` ✅ |
| ⑤ | 匿名访问 | false | `is_followed = False` ✅ |
| ⑥ | 评论域 author（关注评论作者） | true | `is_followed = True` ✅ |
| ⑦ | 关注接口本身 | `{"following":true,"changed":true}` | ✅ |

关键一条是 ②③ 的**同一接口前后对比**（排除了「换了接口才生效」的可能）：

```
① 未关注时      author: maplene is_followed = False
② 执行关注      {"status_code":0,"data":{"following":true,"changed":true}}
③ 关注后        author: maplene is_followed = True
⑦ 取消关注后    author: maplene is_followed = False
```

### 5.2 质量门

```
gofmt -l internal/          空
go build ./...              无输出
go vet ./...                零输出
go test ./... -count=1      17 包全绿
```

## 六、影响与风险

### 6.1 行为变化

- `author.is_followed` 从**常量 false** 变为真实关注态。
- 未登录请求：保持 false，**响应体与修复前完全一致**（零影响）。
- 已登录请求：字段值可能由 false 变 true —— 这正是要修的。

### 6.2 性能

每页**多 1 次 SQL**（`WHERE follower_id=? AND following_id IN (...)`），
与原有 5 次批量查询同量级，不随页大小增长。未登录不查。

### 6.3 同类风险（已排查）

同一处代码还有没有别的「声明未接线」字段？本轮逐个核对 `AuthorBrief`：

| 字段 | 状态 |
|---|---|
| `IsFollowed` | ✅ 本轮修复 |
| `EquippedDecorations` | ✅ 2026-12-02 已修 |
| `Certification` | ⚠️ **仍恒为 nil**（`dto.AuthorDto.Certification` 有字段、无填充点）— 已在 reports/22 §六 登记 |
| 其余 14 个 | ✅ 均由 `authorBrief()` 从 `model.User` 显式搬运 |

### 6.4 为什么单测没抓到

`authorBriefDto` 有单测（断言 `IsFollowed` 透传），但测试输入是手工构造的
`AuthorBrief{IsFollowed: true}` → 断言的是「透传」而非「填充」。
**填充发生在 `ResolveAuthors`，它依赖 DB，项目无 sqlite 驱动，没有覆盖。**

这条已进 `reports/` 的「同类坑」清单：**「DTO 有字段 + 能序列化」不等于「有值」**，
必须真机验证字段非默认值。