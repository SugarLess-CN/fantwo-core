package infra

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/SugarLess-CN/fantwo-core/internal/config"
)

// TestResolveLocalUploadPath 路径解析的各种形态。
//
// 改前的 bug 是 `strings.HasPrefix(up.Path, "./uploads")` 恒为 false，本地文件从不被删。
// 这张表把每种存储形态下 up.Path 的样子都列出来，任何一种解析不到根目录内都算失败。
func TestResolveLocalUploadPath(t *testing.T) {
	// 用带盘符/前导斜杠的真实绝对路径：Windows 上 "\srv" 没有盘符**不是**绝对路径，
	// filepath.IsAbs 会返回 false，测不到「绝对路径」分支。
	root := filepath.Join(t.TempDir(), "uploads")
	cwd := filepath.Dir(root)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	rel := func(parts ...string) string { return filepath.Join(append([]string{root}, parts...)...) }
	stem := filepath.Join("2026", "12", "a.png")

	cases := []struct {
		name string
		path string
		want string // 期望解析到的绝对路径；"" 表示应拒绝
	}{
		{"写入侧的落盘路径（本地模式常态，相对路径）", filepath.Join(".", "uploads") + string(filepath.Separator) + stem, rel(stem)},
		{"绝对路径", rel(stem), rel(stem)},
		// S3 风格的 "uploads/…" 相对键按 cwd 解析会落到 cwd/uploads 而非根目录 → 拒绝（留孤儿，不猜）
		{"正斜杠相对键（FromSlash 归一后与反斜杠等价，通过）", "uploads/" + filepath.ToSlash(stem), rel(stem)},
		// 根目录改过名：旧前缀的路径不在当前根目录内 → 拒绝。宁可留孤儿也不删错。
		{"根目录改过名（拒绝，不猜）", filepath.Join("old_uploads") + string(filepath.Separator) + stem, ""},
		// 不带根目录名的相对键按 cwd 解析落在 cwd/2026/…，不在根目录内 → 同样拒绝
		{"不带根目录名的相对键（拒绝，不猜）", stem, ""},
		{"目录穿越到根内（../ 归一后仍在根内，安全）", filepath.Join(".", "uploads", "..", "uploads", "2026", "a.png"), filepath.Join(root, "2026", "a.png")},
		{"目录穿越到根外", filepath.Join(".", "uploads", "..", "secret.txt"), ""},
		{"逃到根目录外的绝对路径", filepath.Join(cwd, "outside", "a.png"), ""},
		{"空路径", "", ""},
		{"只是根目录本身", filepath.Join(".", "uploads"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, ok := resolveLocalUploadPath(c.path, root, cwd)
			if c.want == "" {
				if ok {
					t.Errorf("应拒绝，却解析到 %q", got)
				}
				return
			}
			if !ok {
				t.Fatalf("应解析到 %q，却被拒绝", c.want)
			}
			if filepath.Clean(got) != filepath.Clean(c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestRemoveLocalUploadFilesDeletesDerivativesOnly 删除必须覆盖全部派生文件，且不碰邻居。
//
// 两个方向都要锁：
//   - 漏删：原图备份 / 缩略图留下 = 孤儿文件占盘（改前的行为）
//   - 误删：stem 前缀相同但不是同一张图的文件（abc.png vs abcd.png、另一个 -wm 后缀的同图）
func TestRemoveLocalUploadFilesDeletesDerivativesOnly(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "2026", "12", "12")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	stem := "deadbeef"
	// 说明：「<stem>.」前缀分支会连带删除 <stem>.xxx 形式的任何文件（如 <stem>.txt）。
	// 这是刻意的保守选择：stem 是内容哈希，同一目录下同 stem 的文件只会是同一张图的派生物；
	// 将来若新增别的派生物类型，它也理应随主文件一起删。
	victims := []string{
		stem + ".png",
		stem + ".original.png",
		stem + "-thumb.jpg", stem + "-small.jpg", stem + "-medium.jpg", stem + "-large.jpg",
	}
	mustKeep := []string{
		stem + "cafe.png",
		stem + "cafe-small.jpg",
		"other.png", "other-small.jpg",
		stem + "-wm043f4f43.png",
		stem + "-wm043f4f43-small.jpg",
	}
	for _, n := range append(append([]string{}, victims...), mustKeep...) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &Infra{cfg: cfgWithLocalDir(root)} // thumbnailSpecs 读不到配置时回落到默认四档
	f.removeLocalUploadFiles(filepath.Join(root, "2026", "12", "12", stem+".png"))

	for _, n := range victims {
		if _, err := os.Stat(filepath.Join(dir, n)); !os.IsNotExist(err) {
			t.Errorf("应删除但仍存在: %s", n)
		}
	}
	for _, n := range mustKeep {
		if _, err := os.Stat(filepath.Join(dir, n)); err != nil {
			t.Errorf("不应删除却被删了: %s", n)
		}
	}
}

// TestRemoveLocalUploadFilesRejectsOutsideRoot 路径逃出根目录时一个文件都不能删。
func TestRemoveLocalUploadFilesRejectsOutsideRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "uploads")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(outside, "important.png")
	if err := os.WriteFile(victim, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &Infra{cfg: cfgWithLocalDir(root)}
	// 构造一个词法上指向根目录外、但用 ../ 伪装的路径
	f.removeLocalUploadFiles(filepath.Join(root, "..", "outside", "important.png"))
	if _, err := os.Stat(victim); err != nil {
		t.Error("根目录外的文件被删了 —— 目录穿越防护失效")
	}
}

// TestRemoveLocalUploadFilesRealRoot 以进程工作目录为基准的相对根目录（真实部署形态）。
func TestRemoveLocalUploadFilesRealRoot(t *testing.T) {
	wd, _ := os.Getwd()
	root := filepath.Join(wd, "testdata_rm_root")
	dir := filepath.Join(root, "2026", "12", "12")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	stem := "abc123"
	for _, n := range []string{stem + ".png", stem + ".original.png", stem + "-small.jpg"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f := &Infra{cfg: cfgWithLocalDir(root)}
	// 与写入侧一致：up.Path = filepath.Join(localDir, filename)
	f.removeLocalUploadFiles(filepath.Join(root, "2026", "12", "12", stem+".png"))
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("应全部删除，仍剩: %v", names)
	}
}

// cfgWithLocalDir 构造只指定本地根目录的 InfraConfig（测试用）。
func cfgWithLocalDir(dir string) *config.InfraConfig {
	c := &config.InfraConfig{}
	c.Storage.LocalDir = dir
	return c
}
