package desk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func workspace(t *testing.T) *os.Root {
	t.Helper()
	d, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { d.Close() })
	return d
}
func TestSaveAndConflict(t *testing.T) {
	d := workspace(t)
	draft, e := Read(d, "中文 空格.txt")
	if e != nil || draft.Exists {
		t.Fatal(draft, e)
	}
	doc, e := Save(d, draft, "测试\r\n")
	if e != nil || doc.Body != "测试\r\n" || !doc.Exists {
		t.Fatal(doc, e)
	}
	if _, e = Save(d, draft, "不要覆盖"); !errors.Is(e, ErrConflict) {
		t.Fatal("overwrote new file", e)
	}
	if _, e = Save(d, doc, "改写"); e != nil {
		t.Fatal(e)
	}
	if _, e = Save(d, doc, "草稿"); !errors.Is(e, ErrConflict) {
		t.Fatal("did not notice concurrent edit", e)
	}
	b, _ := d.ReadFile(doc.Name)
	if string(b) != "改写" {
		t.Fatal(string(b))
	}
	ls, e := List(d, ".")
	if e != nil || !reflect.DeepEqual(ls, []string{doc.Name}) {
		t.Fatal(ls, e)
	}
}
func TestBounds(t *testing.T) {
	d := workspace(t)
	outside := t.TempDir()
	for _, name := range []string{"", "..", "a/../../test", filepath.Join(outside, "x"), ".", "a\x00b"} {
		if _, e := Read(d, name); e == nil {
			t.Errorf("accepted %q", name)
		}
	}
	for _, v := range []string{"a\x00b", string([]byte{255}), strings.Repeat("a", Limit+1)} {
		f, _ := Read(d, "new")
		if _, e := Save(d, f, v); e == nil {
			t.Fatal("unacceptable file")
		}
	}
	if e := d.Symlink(outside, "link"); e != nil {
		t.Skip(e)
	}
	if e := os.WriteFile(filepath.Join(outside, "other"), []byte("test"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := Read(d, "link/other"); e == nil {
		t.Fatal("escaped")
	}
	if _, e := List(d, "link"); e == nil {
		t.Fatal("escaped list")
	}
	if _, e := Save(d, Document{Name: "link/new", mode: 0600}, "a"); e == nil {
		t.Fatal("escaped write")
	}
	if _, e := os.Stat(filepath.Join(outside, "new")); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("external file created")
	}
}
func TestParse(t *testing.T) {
	a, e := Parse(`"C:\Program Files\test.exe" --flag '空 格' "" | > $HOME`)
	if e != nil || !reflect.DeepEqual(a, []string{`C:\Program Files\test.exe`, "--flag", "空 格", "", "|", ">", "$HOME"}) {
		t.Fatal(a, e)
	}
	for _, s := range []string{"", "'incomplete", "test\nnext"} {
		if _, e := Parse(s); e == nil {
			t.Fatal("invalid command", s)
		}
	}
}
func TestProcess(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("uses coreutils")
	}
	d := workspace(t)
	out := Run(context.Background(), d.Name(), []string{"pwd"})
	if out.Err != nil || strings.TrimSpace(out.Text) != d.Name() {
		t.Fatal(out)
	}
	out = Run(context.Background(), d.Name(), []string{"printf", "%s", "safe; $(echo nope)"})
	if out.Err != nil || out.Text != "safe; $(echo nope)" {
		t.Fatal(out)
	}
	out = Run(context.Background(), d.Name(), []string{"head", "-c", "150000", "/dev/zero"})
	if !out.Truncated || out.Err != nil {
		t.Fatal("limit")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	out = Run(ctx, d.Name(), []string{"sleep", "5"})
	if !errors.Is(out.Err, context.DeadlineExceeded) || time.Since(start) > 2*time.Second {
		t.Fatal(out)
	}
	out = Run(context.Background(), d.Name(), []string{"false"})
	if out.Code != 1 || out.Err == nil {
		t.Fatal(out)
	}
}
