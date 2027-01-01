package notes

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveDirectoryGrantTransaction(t *testing.T) {
	ctx := context.Background()
	paths := []string{t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()}
	var roots []*os.Root
	for i, p := range paths {
		if err := os.WriteFile(filepath.Join(p, "case.txt"), []byte{byte('A' + i)}, 0600); err != nil {
			t.Fatal(err)
		}
		r, e := os.OpenRoot(p)
		if e != nil {
			t.Fatal(e)
		}
		roots = append(roots, r)
		defer r.Close()
	}
	ctx = WithFolders(ctx, []Folder{{Root: roots[1]}, {Root: roots[2]}})
	w, e := openSet(ctx, roots[0], Project(false), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	l := &LiveFolders{}
	l.bind(ctx, w, Project(false))
	defer l.unbind()
	read := func(id string, expected string) {
		r, done := l.perform(ctx, Action{Tool: "read", File: "@" + id + "/project/case.txt"})
		done()
		if r.Code != "ok" || r.Output != expected {
			t.Fatalf("%s got %+v", id, r)
		}
	}
	read("r1", "A")
	read("r2", "B")
	read("r3", "C")
	retired := w.byID["r2"].w
	jobctx, cancel := context.WithCancel(ctx)
	p := &program{id: "fake", cancel: cancel, done: make(chan struct{})}
	retired.process = p
	go func() { <-jobctx.Done(); close(p.done) }()
	// Replace an extra directory without touching the other roots or the pairing.
	plan, e := l.Prepare([]FolderGrant{{Path: paths[0]}, {Path: paths[2]}, {Path: paths[3]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	if p.active() {
		t.Fatal("revoked project program still active")
	}
	if w.byID["r2"] != nil {
		t.Fatal("retired id still present")
	}
	if _, e := retired.root.Stat("."); e == nil {
		t.Fatal("retired root still open")
	}
	read("r1", "A")
	read("r3", "C")
	read("r4", "D")
	r, done := l.perform(ctx, Action{Tool: "read", File: "@r2/project/case.txt"})
	done()
	if r.Code != "not_shared" {
		t.Fatal(r)
	}
	// Downgrade to media-receive only; old id must neither be reused nor read.
	plan, e = l.Prepare([]FolderGrant{{Path: paths[0]}, {Path: paths[2], MediaOnly: true, Receive: true}, {Path: paths[3]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	if w.byID["r3"] != nil || w.byID["r5"] == nil || w.byID["r5"].w.project || w.byID["r5"].receive == nil {
		t.Fatal("wrong downgrade")
	}
	r, done = l.perform(ctx, Action{Tool: "read", File: "@r5/project/case.txt"})
	done()
	if r.Code != "denied" {
		t.Fatal(r)
	}
	read("r4", "D")
	// A failed or aborted transaction doesn't change active grants.
	if _, e = l.Prepare([]FolderGrant{{Path: paths[0]}, {Path: paths[0]}}); e == nil {
		t.Fatal("duplicate accepted")
	}
	plan, e = l.Prepare([]FolderGrant{{Path: paths[3]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Abort() // primary removal can be prepared without rebinding r1
	plan, e = l.Prepare([]FolderGrant{{Path: paths[0]}, {Path: paths[1]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Abort()
	read("r4", "D")
	// A re-added folder receives a new, never-recycled selector.
	plan, e = l.Prepare([]FolderGrant{{Path: paths[0]}, {Path: paths[1]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	read("r6", "B")
	if w.byID["r2"] != nil || w.byID["r3"] != nil || w.byID["r4"] != nil || w.byID["r5"] != nil {
		t.Fatal("retired id reused")
	}
	plan, e = l.Prepare([]FolderGrant{{Path: paths[1]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	if w.byID["r1"] != nil {
		t.Fatal("r1 was reassigned")
	}
	read("r6", "B")
	r, done = l.perform(ctx, Action{Tool: "read", File: "project/case.txt"})
	done()
	if r.Code != "not_shared" {
		t.Fatal("implicit request reached new root", r)
	}
	plan, e = l.Prepare(nil)
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	if len(w.roots) != 0 {
		t.Fatal("revoke all failed")
	}
	r, done = l.perform(ctx, Action{Tool: "run", Preset: "scope"})
	done()
	if r.Code != "ok" || !strings.Contains(r.Output, `"roots":[]`) {
		t.Fatal(r)
	}
	r, done = l.perform(ctx, Action{Tool: "run", Preset: "version"})
	done()
	if r.Code != "ok" {
		t.Fatal("connection no longer responds", r)
	}
	plan, e = l.Prepare([]FolderGrant{{Path: paths[0]}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	read("r7", "A")
	if w.byID["r1"] != nil {
		t.Fatal("old primary id recycled")
	}
}

func TestLiveDirectoryChangesWaitForCurrentFrame(t *testing.T) {
	ctx := context.Background()
	r, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	w, e := openSet(ctx, r, Project(false), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	l := &LiveFolders{}
	l.bind(ctx, w, Project(false))
	defer l.unbind()
	_, release := l.perform(ctx, Action{Tool: "run", Preset: "scope"})
	started := make(chan struct{})
	complete := make(chan error, 1)
	dir := t.TempDir()
	go func() {
		close(started)
		p, e := l.Prepare([]FolderGrant{{Path: r.Name()}, {Path: dir}})
		if e == nil {
			p.Commit()
		}
		complete <- e
	}()
	<-started
	select {
	case e := <-complete:
		release()
		t.Fatalf("change crossed current frame: %v", e)
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case e := <-complete:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("change not applied")
	}
	if w.byID["r2"] == nil {
		t.Fatal("new grant missing")
	}
}

func TestLiveTextPrimaryReplacement(t *testing.T) {
	ctx := context.Background()
	p := t.TempDir()
	q := t.TempDir()
	root, e := os.OpenRoot(p)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	w, e := openSet(ctx, root, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	l := &LiveFolders{}
	l.bind(ctx, w, nil)
	defer l.unbind()
	r, done := l.perform(ctx, Action{Tool: "write", File: "draft.txt", Base: "new", Text: "only old directory"})
	done()
	if r.Code != "ok" {
		t.Fatal(r)
	}
	plan, e := l.Prepare([]FolderGrant{{Path: q, Text: true}})
	if e != nil {
		t.Fatal(e)
	}
	plan.Commit()
	if w.byID["r1"] != nil || w.byID["r2"] == nil {
		t.Fatal("primary selector rebound")
	}
	r, done = l.perform(ctx, Action{Tool: "list", File: "@r2/"})
	done()
	if r.Code != "ok" || r.Output != "" {
		t.Fatal("old text copied", r)
	}
	r, done = l.perform(ctx, Action{Tool: "write", File: "@r2/draft.txt", Base: "new", Text: "new workspace"})
	done()
	if r.Code != "ok" {
		t.Fatal(r)
	}
}
