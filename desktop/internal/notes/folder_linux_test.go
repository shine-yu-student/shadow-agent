package notes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFolderScopeAndRefresh(t *testing.T) {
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
	defer w.Close()
	list := func() []Media {
		r := w.Perform(t.Context(), Action{Tool: "run", Preset: "media"})
		var ms []Media
		if r.Code != "ok" || r.More || r.Rev != sum(r.Output) || json.Unmarshal([]byte(r.Output), &ms) != nil {
			t.Fatal(r)
		}
		return ms
	}
	data := []byte("\x89PNG\r\n\x1a\nfixture")
	put := func(name string, body []byte) {
		if e := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0700); e != nil {
			t.Fatal(e)
		}
		if e := root.WriteFile(name, body, 0600); e != nil {
			t.Fatal(e)
		}
	}
	put("photos/一.png", data)
	if len(list()) != 0 {
		t.Fatal("folder auto-enabled")
	}
	w.folder = root
	put(".hidden/h.png", data)
	put("Shadow-backup-test/a.png", data)
	put("src.ts", []byte("let data = 0;"))
	put("fake.jpg", []byte("this is not a photo"))
	put("hard.png", data)
	if e := os.Link(dir+"/hard.png", dir+"/alias.png"); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(dir+"/photos/一.png", dir+"/link.png"); e != nil {
		t.Fatal(e)
	}
	outside := t.TempDir()
	if e := os.WriteFile(outside+"/private.png", data, 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, dir+"/outside"); e != nil {
		t.Fatal(e)
	}
	first := list()
	if len(first) != 1 || first[0].Name != "photos/一.png" || w.project || w.allowBuild {
		t.Fatal(first)
	}
	id := first[0].ID
	read := func(id string) string {
		return w.Perform(t.Context(), Action{Tool: "media", Preset: "raw", File: id}).Code
	}
	if read(id) != "ok" {
		t.Fatal("read")
	}
	put("new.png", data)
	if got := list(); len(got) != 2 || got[1].ID != id {
		t.Fatal(got)
	}
	if e := root.Rename("photos", "old"); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink("old", dir+"/photos"); e != nil {
		t.Fatal(e)
	}
	if read(id) != "conflict" {
		t.Fatal("followed symlink")
	}
	if len(list()) != 2 || read(id) != "not_shared" {
		t.Fatal("retired id")
	}
	id = list()[0].ID
	st, _ := root.Stat("new.png")
	time.Sleep(5 * time.Millisecond)
	put("new.png", []byte("\x89PNG\r\n\x1a\nchanged"))
	if e := os.Chtimes(dir+"/new.png", st.ModTime(), st.ModTime()); e != nil {
		t.Fatal(e)
	}
	if read(id) != "conflict" || list()[0].ID == id {
		t.Fatal("replacement accepted")
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, e := w.scanMedia(ctx); e != context.Canceled {
		t.Fatal(e)
	}
}
