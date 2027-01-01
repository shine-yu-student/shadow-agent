package notes

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaConsentAndChanges(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "demo.mp4")
	data := []byte(strings.Repeat("x", MediaFrame+1))
	if e := os.WriteFile(f, data, 0600); e != nil {
		t.Fatal(e)
	}
	w := setup(t, nil)
	query := Action{Tool: "media", File: "m1", Preset: "raw"}
	perform := func(a Action) Outcome { return w.Perform(t.Context(), a) }
	if perform(query).Code != "not_shared" {
		t.Fatal("unshared")
	}
	m, e := OpenMedia(t.Context(), f, 1)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	w.media = []*Media{m}
	catalog := perform(Action{Tool: "run", Preset: "media"})
	if catalog.Code != "ok" || strings.Contains(catalog.Output, dir) || !strings.Contains(catalog.Output, "demo.mp4") {
		t.Fatal("catalog")
	}
	r := perform(query)
	if r.Code != "ok" || !r.More || r.Rev != sum(string(data[:MediaFrame])) {
		t.Fatal(r.Code)
	}
	query.Offset = MediaFrame
	r = perform(query)
	if r.More || r.Output != base64.StdEncoding.EncodeToString([]byte("x")) {
		t.Fatal(r.Code)
	}
	if e := os.WriteFile(f, []byte("replaced"), 0600); e != nil {
		t.Fatal(e)
	}
	if perform(query).Code != "conflict" {
		t.Fatal("media changed")
	}
	if perform(Action{Tool: "media", File: "../demo.mp4", Preset: "raw"}).Code != "denied" {
		t.Fatal("path")
	}
	if e := os.Symlink(f, filepath.Join(dir, "old.mp4")); e == nil {
		if _, e := OpenMedia(t.Context(), filepath.Join(dir, "old.mp4"), 2); e == nil {
			t.Fatal("symlink")
		}
	}
}
