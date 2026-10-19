package filekind

import "testing"

func TestClassifyBasics(t *testing.T) {
	cases := []struct {
		name      string
		size      int64
		wantKind  Kind
		wantText  bool
		wantEdit  bool
		wantImage bool
	}{
		{"photo.jpg", 1000, KindImage, false, false, true},
		{"photo.PNG", 1000, KindImage, false, false, true},
		{"doc.pdf", 1000, KindPDF, false, false, false},
		{"notes.txt", 1000, KindText, true, true, false},
		{"README.md", 1000, KindText, true, true, false},
		{"main.go", 1000, KindText, true, true, false},
		{"big.txt", MaxEditTextBytes + 1, KindText, true, false, false}, // 超大不可编辑
		{"archive.zip", 1000, KindArchive, false, false, false},
		{"song.mp3", 1000, KindAudio, false, false, false},
		{"movie.mp4", 1000, KindVideo, false, false, false},
		{"data.bin", 1000, KindOther, false, false, false},
		{"Makefile", 1000, KindText, true, true, false},
	}
	for _, c := range cases {
		got := Classify(c.name, c.size)
		if got.Kind != c.wantKind {
			t.Errorf("Classify(%s).Kind = %s, want %s", c.name, got.Kind, c.wantKind)
		}
		if got.IsText != c.wantText {
			t.Errorf("Classify(%s).IsText = %v, want %v", c.name, got.IsText, c.wantText)
		}
		if got.CanEdit != c.wantEdit {
			t.Errorf("Classify(%s).CanEdit = %v, want %v", c.name, got.CanEdit, c.wantEdit)
		}
		if got.IsImage != c.wantImage {
			t.Errorf("Classify(%s).IsImage = %v, want %v", c.name, got.IsImage, c.wantImage)
		}
	}
}

func TestTSDisambiguation(t *testing.T) {
	// 小 .ts = TypeScript 源码；大 .ts = MPEG-TS 视频
	src := Classify("app.ts", 5000)
	if !src.IsText || !src.CanEdit {
		t.Errorf("小 .ts 应为可编辑文本: %+v", src)
	}
	video := Classify("capture.ts", 5<<20)
	if video.IsText || video.IsVideo == false {
		t.Errorf("大 .ts 应为视频: %+v", video)
	}
}

func TestIsBinary(t *testing.T) {
	if IsBinary([]byte("plain text 中文混合\n第二行\r\n")) {
		t.Error("UTF-8 文本不应判为二进制")
	}
	if IsBinary([]byte{}) {
		t.Error("空内容不是二进制")
	}
	if !IsBinary([]byte{'P', 'K', 3, 4, 0, 1, 0, 0, 0, 0}) {
		t.Error("含 NUL 的内容应是二进制")
	}
	if !IsBinary([]byte{0x1b, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07}) {
		t.Error("大量控制字符应是二进制")
	}
}

func TestHumanSize(t *testing.T) {
	cases := map[int64]string{
		0:          "0 B",
		512:        "512 B",
		1024:       "1.0 KB",
		1536:       "1.5 KB",
		1048576:    "1.0 MB",
		1073741824: "1.0 GB",
	}
	for in, want := range cases {
		if got := HumanSize(in); got != want {
			t.Errorf("HumanSize(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestThumbable(t *testing.T) {
	if !Classify("a.jpg", 1).IsThumbable() {
		t.Error("jpg 应可缩略")
	}
	if !Classify("a.webp", 1).IsThumbable() {
		t.Error("webp 应可缩略")
	}
	if Classify("a.svg", 1).IsThumbable() {
		t.Error("svg 不应走位图缩略")
	}
	if Classify("a.gif", 1).IsThumbable() == false {
		t.Error("gif 应可缩略")
	}
	if Classify("a.pdf", 1).IsThumbable() {
		t.Error("pdf 不应走缩略图")
	}
}
