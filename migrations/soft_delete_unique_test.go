package migrations

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestSoftDeleteUniqueIndexesArePartial 锁死 F-018：软删表的唯一索引必须是**部分索引**
// （带 WHERE deleted_at = 0），否则「取消→再操作」会撞唯一键 → 接口 500。
//
// 历史缺陷：tag_follows / comment_likes / article_favorites / article_dislikes 都嵌
// BaseModel（软删），但 AutoMigrate 建的唯一索引是 UNIQUE(user_id, tag_id) 不含 deleted_at。
// 取消关注走软删（行还在）→ 再关注时 FindFollow 查不到（软删过滤）判定「未关注」
// → INSERT 撞 uk_tag_follows_user_tag（SQLSTATE 23505）→ 500。
// 而列表接口过滤 deleted_at=0 也查不到 → 前端显示「未关注」。
// 用户陷入「显示未关注，一点关注就 500」的死循环，无法自愈。
//
// 为什么静态断言：需要真库才能验索引定义，go.mod 无 sqlite 驱动。
// 这里检查迁移源码里四张表都走了「DROP + CREATE ... WHERE deleted_at = 0」。
func TestSoftDeleteUniqueIndexesArePartial(t *testing.T) {
	src, err := os.ReadFile("content.go")
	if err != nil {
		t.Fatalf("读 content.go 失败: %v", err)
	}
	text := string(src)

	if !strings.Contains(text, "fixSoftDeleteUniqueIndexes") {
		t.Fatal("缺少 fixSoftDeleteUniqueIndexes —— F-018 修复被移除")
	}
	// 必须在 AutoMigrate 之后调用（否则 AutoMigrate 会把部分索引重建回全量）
	mi := strings.Index(text, "db.AutoMigrate(ContentModels()...)")
	fi := strings.Index(text, "return fixSoftDeleteUniqueIndexes(db)")
	if mi < 0 || fi < 0 || fi < mi {
		t.Error("fixSoftDeleteUniqueIndexes 必须在 AutoMigrate **之后**调用，" +
			"否则 AutoMigrate 会把部分索引重建回全量唯一索引")
	}

	for _, idx := range []string{
		"uk_tag_follows_user_tag",
		"uk_comment_likes_user_comment",
		"uk_article_favorites_user_article",
		"uk_article_dislikes_user_article",
	} {
		if !strings.Contains(text, idx) {
			t.Errorf("迁移未覆盖索引 %s —— 该表的「取消→再操作」仍会 500（F-018 回归）", idx)
		}
	}

	// 建索引**语句**必须带 WHERE deleted_at = 0。
	// 只看代码行（跳过 // 注释）—— 否则注释里的同样文本会让断言恒真，
	// 反向验证（删掉 SQL 里的 WHERE）就抓不到，测试变成空转。
	var codeLines []string
	for _, ln := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "//") {
			continue
		}
		codeLines = append(codeLines, ln)
	}
	code := strings.Join(codeLines, "\n")
	partial := regexp.MustCompile("`[^`]*WHERE deleted_at = 0[^`]*`")
	if !partial.MatchString(code) {
		t.Error("建索引 SQL 缺少 `WHERE deleted_at = 0` —— 不是部分索引，软删行仍占唯一键（F-018 回归）")
	}
}
