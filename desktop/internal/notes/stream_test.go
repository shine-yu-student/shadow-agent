package notes

import (
	"bufio"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestUnicodeFrames(t *testing.T) {
	for _, n := range []int{0, 1, 4097, Frame - 3, Frame - 2, Frame - 1, Frame, Frame + 1, Frame * 2} {
		for _, tail := range []string{"", "🙂", "中文", "\r\n"} {
			want := strings.Repeat("x", n) + tail
			r := bufio.NewReaderSize(strings.NewReader(want), Frame+1)
			var got strings.Builder
			for {
				piece, more, err := next(r)
				if err != nil || len(piece) > Frame || !utf8.ValidString(piece) || more && piece == "" {
					t.Fatalf("size %d error %v", n, err)
				}
				got.WriteString(piece)
				if !more {
					break
				}
			}
			if got.String() != want {
				t.Fatalf("corrupted at %d", n)
			}
		}
	}
	for _, s := range []string{"\xff", "\x00", strings.Repeat("a", Frame-1) + "\xf0\x80"} {
		if err := Filter("--text-stats", strings.NewReader(s), io.Discard); err == nil {
			t.Fatal("invalid text accepted")
		}
	}
}
func hasNoPartials(t *testing.T, w *Workspace) {
	t.Helper()
	entries, e := os.ReadDir(w.root.Name())
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range entries {
		if strings.HasPrefix(x.Name(), ".partial-") {
			t.Fatal("leftover", x.Name())
		}
	}
}
func TestAtomicCancellationAndStaleOffset(t *testing.T) {
	w := setup(t, nil)
	ctx := t.Context()
	first := Action{Tool: "write", File: Draft, Base: "new", Text: strings.Repeat("x", Frame), More: true}
	start := func() {
		if r := w.Perform(ctx, first); r.Code != "ok" || !r.More || r.Rev != "" {
			t.Fatal(r.Code)
		}
		if _, e := w.root.Lstat(Draft); !os.IsNotExist(e) {
			t.Fatal("published early")
		}
	}
	start()
	last := Action{Tool: "write", File: Draft, Base: "new", Text: "好", Offset: Frame - 1}
	if r := w.Perform(ctx, last); r.Code != "conflict" {
		t.Fatal(r.Code)
	}
	hasNoPartials(t, w)
	start()
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	last.Offset = Frame
	if r := w.Perform(cancelCtx, last); r.Code != "stopped" {
		t.Fatal(r.Code)
	}
	hasNoPartials(t, w)
	start()
	if e := os.WriteFile(filepath.Join(w.root.Name(), w.active.stage), []byte("modified"), 0600); e != nil {
		t.Fatal(e)
	}
	if r := w.Perform(ctx, last); r.Code != "conflict" {
		t.Fatal(r.Code)
	}
	hasNoPartials(t, w)
	start()
	final := w.Perform(ctx, last)
	if final.Code != "ok" || final.Rev != sum(first.Text+last.Text) || final.More {
		t.Fatal(final.Code)
	}
	hasNoPartials(t, w)
	read := Action{Tool: "read", File: Draft}
	if r := w.Perform(ctx, read); !r.More || r.Output != first.Text || r.Rev != final.Rev {
		t.Fatal("unexpected first part")
	}
	read.Offset = Frame
	if r := w.Perform(ctx, read); r.More || r.Output != last.Text || r.Rev != final.Rev {
		t.Fatal("unexpected last part")
	}
	hasNoPartials(t, w)
	first.Base = final.Rev
	last.Base = final.Rev
	if r := w.Perform(ctx, first); !r.More {
		t.Fatal(r.Code)
	}
	path := filepath.Join(w.root.Name(), Draft)
	if e := os.WriteFile(path, []byte("my edit"), 0600); e != nil {
		t.Fatal(e)
	}
	if r := w.Perform(ctx, last); r.Code != "conflict" {
		t.Fatal(r.Code)
	}
	got, e := os.ReadFile(path)
	if e != nil || string(got) != "my edit" {
		t.Fatal("local edit overwritten")
	}
	hasNoPartials(t, w)
}
func TestSnapshotRecheckedBeforeOpen(t *testing.T) {
	root, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	path := filepath.Join(root.Name(), "sample.txt")
	if e = os.WriteFile(path, []byte(strings.Repeat("中文\n", 200000)), 0600); e != nil {
		t.Fatal(e)
	}
	snap, e := Select(t.Context(), root, "sample.txt")
	if e != nil || snap.Size != 1400000 {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, []byte("private local change"), 0600); e != nil {
		t.Fatal(e)
	}
	if w, e := New(root, snap); e == nil {
		w.Close()
		t.Fatal("stale snapshot accepted")
	}
	entries, e := os.ReadDir(root.Name())
	if e != nil || len(entries) != 1 {
		t.Fatal("unexpected directory", e)
	}
}
func TestCloseDuringTransfer(t *testing.T) {
	dir := t.TempDir()
	root, e := os.OpenRoot(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	w, e := New(root, nil)
	if e != nil {
		t.Fatal(e)
	}
	if !w.Perform(t.Context(), Action{Tool: "write", File: Result, Base: "new", Text: "started", More: true}).More {
		t.Fatal("missing continuation")
	}
	w.Close()
	entries, e := os.ReadDir(filepath.Join(dir, w.Name))
	if e != nil || len(entries) > 0 {
		t.Fatal("incomplete transfer left files", e)
	}
}
