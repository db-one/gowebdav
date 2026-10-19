package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRingQuery(t *testing.T) {
	l := New(10, Debug, "text")
	for i := 0; i < 25; i++ {
		e := l.With(KindWeb).Path("/f" + itoa(i))
		if i%5 == 0 {
			e.Error()
		} else {
			e.Info()
		}
	}
	if l.Len() != 10 {
		t.Errorf("环形缓冲应保留 10 条，得到 %d", l.Len())
	}
	// 最新的 seq 应为 25
	all := l.Query(Query{Limit: 100})
	if len(all) != 10 {
		t.Fatalf("Query 全量: %d", len(all))
	}
	if all[0].Seq != 25 || all[9].Seq != 16 {
		t.Errorf("顺序错误: first=%d last=%d", all[0].Seq, all[9].Seq)
	}
	// level 过滤
	errs := l.Query(Query{Level: "error", Limit: 100})
	for _, r := range errs {
		if r.Level != "error" {
			t.Errorf("level 过滤混入: %s", r.Level)
		}
	}
	if len(errs) == 0 {
		t.Error("应有 error 记录")
	}
	// 关键字
	kw := l.Query(Query{Q: "f20", Limit: 10})
	if len(kw) != 1 || kw[0].Path != "/f20" {
		t.Errorf("关键字过滤错误: %d", len(kw))
	}
	// 分页：before
	page := l.Query(Query{Limit: 4, Before: 25})
	if len(page) != 4 || page[0].Seq != 24 || page[3].Seq != 21 {
		t.Errorf("分页错误: first=%d n=%d", page[0].Seq, len(page))
	}
}

func TestSubscribe(t *testing.T) {
	l := New(100, Debug, "text")
	ch := l.Subscribe()
	defer l.Unsubscribe(ch)

	l.With(KindFile).Path("/live").Info()
	select {
	case rec := <-ch:
		if rec.Path != "/live" {
			t.Errorf("订阅收到错误记录: %+v", rec)
		}
	case <-time.After(time.Second):
		t.Fatal("订阅超时未收到记录")
	}
}

func TestAuditFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "audit.log")
	l := New(100, Error, "text") // stdout 级别高，减少噪音
	if err := l.EnableAuditFile(p); err != nil {
		t.Fatal(err)
	}
	l.With(KindAuth).Remote("1.2.3.4").Msgf("测试审计").Warn()
	l.With(KindTrash).Path("/x").Msgf("删除").Info()
	_ = l.Close()

	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("审计应有 2 行，得到 %d: %q", len(lines), string(b))
	}
	if !strings.Contains(lines[0], `"kind":"auth"`) || !strings.Contains(lines[0], "1.2.3.4") {
		t.Errorf("审计行字段错误: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"kind":"trash"`) {
		t.Errorf("审计行字段错误: %s", lines[1])
	}
}

func TestParseLevel(t *testing.T) {
	if ParseLevel("warn") != Warn || ParseLevel("ERROR") != Error || ParseLevel("bogus") != Info {
		t.Error("ParseLevel 错误")
	}
	if Debug.String() != "debug" || Warn.String() != "warn" {
		t.Error("Level.String 错误")
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}
