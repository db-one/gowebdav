package storage

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestClean(t *testing.T) {
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{"", "/", false},
		{"/", "/", false},
		{"a/b", "/a/b", false},
		{"/a/b/", "/a/b", false},
		{"./a/../b", "/b", false},
		{"/a/../../etc/passwd", "/etc/passwd", false}, // 归一化后仍在根内语义下
		{`C:\evil`, "/C:/evil", false},
		{"/a\x00b", "", true},
	}
	for _, c := range cases {
		got, err := Clean(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("Clean(%q) 应报错，得到 %q", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("Clean(%q) 报错: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("Clean(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := t.TempDir()
	s, err := NewStore(root, false, false)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s, root
}

func TestResolveSymlinkEscape(t *testing.T) {
	s, root := newTestStore(t)
	// 指向根目录外的符号链接
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Skipf("无法创建符号链接（容器可能禁用）: %v", err)
	}

	if _, err := s.Resolve("/escape", true); err != nil {
		t.Fatalf("follow=true 时应允许: %v", err)
	}
	if _, err := s.Resolve("/escape/secret.txt", false); err != ErrEscape {
		t.Errorf("follow=false 时越界链接应返回 ErrEscape，得到 %v", err)
	}
	if _, err := s.Resolve("/escape/new.txt", false); err != ErrEscape {
		t.Errorf("在越界目录下创建也应 ErrEscape，得到 %v", err)
	}

	// 正常路径不受影响
	if _, err := s.Resolve("/normal/file.txt", false); err != nil {
		t.Errorf("正常创建路径应通过，得到 %v", err)
	}
}

func TestListHidesTrashAndSorts(t *testing.T) {
	s, root := newTestStore(t)
	mk := func(name string) {
		if err := os.Mkdir(filepath.Join(root, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	touch := func(name string) {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("Zebra")
	mk("apple")
	touch("10.txt")
	touch("2.txt")
	touch("Apple.md")
	touch("banana.TXT")
	mk(".gowebdav_trash")

	entries, err := s.List("/", "/.gowebdav_trash")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name)
	}
	got := strings.Join(names, ",")
	want := "apple,Zebra,2.txt,10.txt,Apple.md,banana.TXT"
	if got != want {
		t.Errorf("排序/隐藏不符:\n got  %s\n want %s", got, want)
	}
}

func TestNaturalLess(t *testing.T) {
	cases := [][2]string{
		{"2.txt", "10.txt"},
		{"a", "B"}, // 不区分大小写
		{"file2", "file10"},
		{"v1.2.0", "v1.10.0"},
		{"abc", "abcd"}, // 短前缀在前
		{"1a", "a1"},    // 数字先于字母
	}
	for _, c := range cases {
		if !NaturalLess(c[0], c[1]) {
			t.Errorf("NaturalLess(%q,%q) 应为 true", c[0], c[1])
		}
		if NaturalLess(c[1], c[0]) {
			t.Errorf("NaturalLess(%q,%q) 应为 false", c[1], c[0])
		}
	}
}

func TestMkdirTouchRenameConflicts(t *testing.T) {
	s, _ := newTestStore(t)

	if _, err := s.Mkdir("/dir1"); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := s.Mkdir("/dir1"); !os.IsExist(err) && err != ErrConflict {
		// os.Mkdir 返回 *PathError IsExist
		if !os.IsExist(err) {
			t.Errorf("重复 Mkdir 应报存在错误，得到 %v", err)
		}
	}
	if _, err := s.Touch("/f.txt"); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	if _, err := s.Touch("/f.txt"); err == nil {
		t.Error("重复 Touch 应报错")
	}
	// 改名
	if _, err := s.Rename("/f.txt", "g.md"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if _, err := s.Stat("/g.md"); err != nil {
		t.Errorf("改名后应存在: %v", err)
	}
	// 非法名
	for _, bad := range []string{"", "  ", "..", "a/b", `a\b`, ".x"} {
		if bad == ".x" {
			continue // .x 合法
		}
		if _, err := s.Rename("/g.md", bad); err == nil {
			t.Errorf("Rename 到 %q 应失败", bad)
		}
	}
}

func TestMoveCopyBatch(t *testing.T) {
	s, root := newTestStore(t)
	must := func(err error, what string) {
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "src"), 0o755), "mk src")
	must(os.MkdirAll(filepath.Join(root, "dst"), 0o755), "mk dst")
	must(os.WriteFile(filepath.Join(root, "src", "a.txt"), []byte("A"), 0o644), "mk a")
	must(os.WriteFile(filepath.Join(root, "dst", "a.txt"), []byte("DST"), 0o644), "mk dst/a")

	// 不覆盖 → failed
	done, failed, err := s.MoveTo([]string{"/src/a.txt"}, "/dst", false, nil)
	if err != nil {
		t.Fatalf("MoveTo: %v", err)
	}
	if len(done) != 0 || len(failed) != 1 {
		t.Errorf("冲突时应 done=0 failed=1，得到 done=%v failed=%v", done, failed)
	}
	// 覆盖 → 成功，目标内容被替换
	done, failed, err = s.MoveTo([]string{"/src/a.txt"}, "/dst", true, nil)
	if err != nil || len(done) != 1 || len(failed) != 0 {
		t.Fatalf("覆盖移动失败: done=%v failed=%v err=%v", done, failed, err)
	}
	b, err := os.ReadFile(filepath.Join(root, "dst", "a.txt"))
	if err != nil || string(b) != "A" {
		t.Errorf("覆盖后内容应为 A，得到 %q err=%v", b, err)
	}

	// 复制目录（递归）
	must(os.MkdirAll(filepath.Join(root, "src", "sub"), 0o755), "mk sub")
	must(os.WriteFile(filepath.Join(root, "src", "sub", "deep.txt"), []byte("deep"), 0o644), "mk deep")
	done, failed, err = s.CopyTo([]string{"/src"}, "/dst", false, nil)
	if err != nil || len(done) != 1 || len(failed) != 0 {
		t.Fatalf("CopyTo: done=%v failed=%v err=%v", done, failed, err)
	}
	if b, e := os.ReadFile(filepath.Join(root, "dst", "src", "sub", "deep.txt")); e != nil || string(b) != "deep" {
		t.Errorf("递归复制内容错误: %q %v", b, e)
	}

	// 自身子目录禁止
	_, failed, _ = s.MoveTo([]string{"/dst"}, "/dst/src", false, nil)
	if len(failed) != 1 {
		t.Errorf("移动到自身子目录应失败")
	}
}

func TestTrashFlow(t *testing.T) {
	s, root := newTestStore(t)
	trash := NewTrash(s, "/.gowebdav_trash", time.Hour, false)

	if err := os.WriteFile(filepath.Join(root, "victim.txt"), []byte("bye"), 0o644); err != nil {
		t.Fatal(err)
	}
	item, err := trash.Move("/victim.txt")
	if err != nil {
		t.Fatalf("Move: %v", err)
	}
	if item.Name != "victim.txt" || item.OrigPath != "/victim.txt" || item.Size != 3 {
		t.Errorf("元数据错误: %+v", item)
	}
	if _, err := os.Stat(filepath.Join(root, "victim.txt")); !os.IsNotExist(err) {
		t.Error("原路径文件应已移走")
	}
	// 列表
	items, err := trash.List()
	if err != nil || len(items) != 1 {
		t.Fatalf("List: %v items=%v", err, items)
	}
	// 回收站路径识别
	if !trash.IsPath("/.gowebdav_trash") || !trash.IsPath("/.gowebdav_trash/abc") || trash.IsPath("/x") {
		t.Error("IsPath 判定错误")
	}
	// 还原（无冲突）
	newPath, err := trash.Restore(item.ID)
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if newPath != "/victim.txt" {
		t.Errorf("还原路径错误: %s", newPath)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "victim.txt")); string(b) != "bye" {
		t.Error("还原后内容错误")
	}

	// 还原到已占用位置 → 自动改名
	if err := os.WriteFile(filepath.Join(root, "victim.txt"), []byte("current"), 0o644); err != nil {
		t.Fatal(err)
	}
	item2, err := trash.Move("/victim.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "victim.txt"), []byte("recreated"), 0o644); err != nil {
		t.Fatal(err)
	}
	restored, err := trash.Restore(item2.ID)
	if err != nil {
		t.Fatalf("冲突还原: %v", err)
	}
	if restored == "/victim.txt" {
		t.Errorf("冲突时应改名还原，却回到原名")
	}
	if !strings.Contains(restored, "(1)") {
		t.Errorf("期望自动改名含 (1)，得到 %s", restored)
	}

	// 过期清理
	item3, _ := trash.Move(restored)
	if item3 == nil {
		// moved path was /victim (1).txt
		t.Fatal("应移动成功")
	}
	// 手动把过期时间改到过去
	restoredPath := item3.OrigPath
	_ = restoredPath
	n, err := trash.CleanExpired(time.Now().Add(2 * time.Hour)) // keep=1h → 全部过期
	if err != nil || n < 1 {
		t.Errorf("清理过期: n=%d err=%v", n, err)
	}
	items, _ = trash.List()
	if len(items) != 0 {
		t.Errorf("清理后应为空: %v", items)
	}
}

func TestTrashReadonly(t *testing.T) {
	s, root := newTestStore(t)
	s.readonly = true
	trash := NewTrash(s, "/.gowebdav_trash", time.Hour, true)
	if err := os.WriteFile(filepath.Join(root, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := trash.Move("/x"); err != ErrReadOnly {
		t.Errorf("只读下 Move 应 ErrReadOnly，得到 %v", err)
	}
	if _, err := s.Mkdir("/d"); err != ErrReadOnly {
		t.Errorf("只读下 Mkdir 应 ErrReadOnly，得到 %v", err)
	}
	if err := s.Remove("/x"); err != ErrReadOnly {
		t.Errorf("只读下 Remove 应 ErrReadOnly，得到 %v", err)
	}
}

func TestSearch(t *testing.T) {
	s, root := newTestStore(t)
	big := strings.Repeat("y", 3000)
	paths := []string{
		"docs/readme.md", "docs/notes.txt", "src/main.go", "src/util.go",
		"src/tests/main.go", "photos/img01.jpg", "photos/img02.jpg", "big.bin",
	}
	for _, p := range paths {
		content := "hello"
		if p == "big.bin" {
			content = big
		}
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(filepath.Join(root, "photos/img01.jpg"), old, old)

	// 关键字
	res, err := s.Search(SearchOpts{Q: "main", Path: "/", Limit: 100}, ".gowebdav_trash", 100000)
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(res.Entries) != 2 {
		t.Errorf("搜索 main 应命中 2 个: %v", pathsOf(res))
	}
	// 通配
	res, _ = s.Search(SearchOpts{Q: "*.go", Path: "/", Limit: 100}, "", 100000)
	if len(res.Entries) != 3 {
		t.Errorf("通配 *.go 应命中 3: %v", pathsOf(res))
	}
	// 类型
	res, _ = s.Search(SearchOpts{Q: "", Path: "/", Type: "dir", Limit: 100}, "", 100000)
	for _, e := range res.Entries {
		if !e.IsDir() {
			t.Errorf("type=dir 混入文件: %s", e.Path)
		}
	}
	// 大小
	res, _ = s.Search(SearchOpts{Path: "/", MinSize: 2000, Limit: 100}, "", 100000)
	if len(res.Entries) != 1 || res.Entries[0].Name != "big.bin" {
		t.Errorf("minSize 过滤错误: %v", pathsOf(res))
	}
	// 时间
	res, _ = s.Search(SearchOpts{Path: "/", MtimeAfter: time.Now().Add(-time.Hour), Limit: 100}, "", 100000)
	for _, e := range res.Entries {
		if e.Name == "img01.jpg" {
			t.Error("mtimeAfter 应排除旧文件")
		}
	}
	// 起始子目录
	res, _ = s.Search(SearchOpts{Path: "/src", Q: "*.go", Limit: 100}, "", 100000)
	if len(res.Entries) != 3 {
		t.Errorf("/src 起始应命中 3: %v", pathsOf(res))
	}
	// limit 截断（Type=file 排除目录，总数 8）
	res, _ = s.Search(SearchOpts{Path: "/", Q: "*", Type: "file", Limit: 2}, "", 100000)
	if !res.Truncated || len(res.Entries) != 2 || res.Total != 8 {
		t.Errorf("limit 截断错误: trunc=%v n=%d total=%d", res.Truncated, len(res.Entries), res.Total)
	}
	// 排序
	res, _ = s.Search(SearchOpts{Path: "/", Q: "img", Sort: "mtime", Order: "desc", Limit: 10}, "", 100000)
	if len(res.Entries) != 2 || res.Entries[0].Name != "img02.jpg" {
		t.Errorf("mtime desc 排序错误: %v", pathsOf(res))
	}
}

func pathsOf(res SearchResult) []string {
	var out []string
	for _, e := range res.Entries {
		out = append(out, e.Path)
	}
	sort.Strings(out)
	return out
}

func TestWriteAtomicPreservesPerm(t *testing.T) {
	s, root := newTestStore(t)
	p := filepath.Join(root, "conf.txt")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	n, err := s.WriteAtomic("/conf.txt", strings.NewReader("new content"), 0o644)
	if err != nil || n != 11 {
		t.Fatalf("WriteAtomic: n=%d err=%v", n, err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "new content" {
		t.Errorf("内容错误: %q", b)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("应保留原权限 0600，得到 %v", fi.Mode().Perm())
	}
	// 无残留临时文件
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".gwdtmp~") {
			t.Errorf("残留临时文件: %s", e.Name())
		}
	}
}
