package notes

import (
	"bytes"
	"encoding/base64"
	"os"
	"strings"
	"testing"
)

func TestReceiveScope(t *testing.T) {
	dir := t.TempDir()
	a, b := testRoot(t, dir+"/work"), testRoot(t, dir+"/gallery")
	ctx := WithReceivers(WithFolders(t.Context(), []Folder{{Root: b, MediaOnly: true}}), b)
	s, e := openSet(ctx, a, Project(false), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	if !strings.Contains(s.scope().Output, "\"media_put\":true") {
		t.Fatal(s.scope())
	}
	data := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{123}, MediaFrame)...)
	makeCall := func(file string, b []byte) Action {
		return Action{Tool: "put", File: file, Text: base64.StdEncoding.EncodeToString(b), Base: sum(string(b))}
	}
	call := func(a Action) Outcome { return s.Perform(ctx, a) }
	for _, name := range []string{"@r1/a.png", "a.png", "@r2/../p.png", "@r2/.hidden/a.png", "@r2/a.py", "@r2/bad.ts", "@r2//abs.png", "@r2/test\n.png", "@r2/a\\b.png"} {
		if call(makeCall(name, data[:100])).Code == "ok" {
			t.Fatal(name)
		}
	}
	if call(makeCall("@r2/fake.png", []byte("plain text file"))).Code != "denied" {
		t.Fatal("accepted fake")
	}
	if e := os.Symlink(dir+"/work", dir+"/gallery/link"); e != nil {
		t.Fatal(e)
	}
	if call(makeCall("@r2/link/out.png", data[:70])).Code == "ok" {
		t.Fatal("symlink")
	}
	name := "生成内容/荷塘 (1).png"
	begin := makeCall("@r2/"+name, data[:MediaFrame])
	begin.More = true
	begin.Base = sum(string(data))
	last := makeCall(begin.File, data[MediaFrame:])
	last.Offset = MediaFrame
	last.Base = begin.Base
	if !call(begin).More {
		t.Fatal("first frame")
	}
	if _, e := b.Lstat(name); !os.IsNotExist(e) {
		t.Fatal("early publish")
	}
	bad := last
	bad.Text = base64.StdEncoding.EncodeToString([]byte("wrong"))
	if call(bad).Code != "conflict" {
		t.Fatal("accepted corruption")
	}
	if !call(begin).More || call(last).Rev != begin.Base {
		t.Fatal("failed publish")
	}
	if call(begin).Code != "conflict" {
		t.Fatal("replacement")
	}
	got, e := b.ReadFile(name)
	if e != nil || !bytes.Equal(data, got) {
		t.Fatal("wrong bytes")
	}
	begin.File = "@r2/incomplete.png"
	if !call(begin).More {
		t.Fatal("partial")
	}
	s.clearUpload()
	files, _ := os.ReadDir(dir + "/gallery")
	for _, f := range files {
		if strings.HasPrefix(f.Name(), ".shadow-") {
			t.Fatal("orphan")
		}
	}
}
func TestExternalSwitch(t *testing.T) {
	dir := t.TempDir()
	a, b := testRoot(t, dir+"/work"), testRoot(t, dir+"/logs")
	body := strings.Repeat("日志\n", 30000)
	for _, n := range []string{"app.log", "daemon.conf", "passwd", "key.pem", "auth.log", ".env", "secret.json"} {
		if e := b.WriteFile(n, []byte(body), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink("daemon.conf", dir+"/logs/link.conf"); e != nil {
		t.Fatal(e)
	}
	ctx := WithReceivers(WithMediaFolder(WithFolders(t.Context(), []Folder{{Root: b, External: true}})), b)
	s, e := openSet(ctx, a, Project(true), nil)
	if e != nil {
		t.Fatal(e)
	}
	if len(s.roots) != 1 {
		t.Fatal("external default allowed")
	}
	s.Close()
	ctx = WithExternal(ctx)
	s, e = openSet(ctx, a, Project(true), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	do := func(a Action) Outcome { return s.Perform(ctx, a) }
	if r := do(Action{Tool: "list", File: "@r2/"}); r.Output != "project/app.log\nproject/daemon.conf" {
		t.Fatal(r)
	}
	x := Action{Tool: "read", File: "@r2/project/app.log"}
	r := do(x)
	if !r.More || r.Rev != sum(body) {
		t.Fatal(r.Code)
	}
	x.Offset = int64(len(r.Output))
	if r.Output+do(x).Output != body {
		t.Fatal("paging")
	}
	for _, bad := range []Action{{Tool: "read", File: "@r2/project/auth.log"}, {Tool: "write", File: "@r2/project/a.txt", Base: "new", Text: "test"}, {Tool: "run", Preset: "build", File: "@r2/"}, {Tool: "run", Preset: "media", File: "@r2/"}, {Tool: "put", File: "@r2/a.png", Base: sum("data"), Text: "ZGF0YQ=="}} {
		if do(bad).Code == "ok" {
			t.Fatal(bad)
		}
	}
	if items, _ := os.ReadDir(dir + "/logs"); len(items) != 8 {
		t.Fatal("changed external directory")
	}
}
func TestSystemConfigSelection(t *testing.T) {
	w := Workspace{external: true, etcOnly: true}
	if !w.externalName("hosts") || !w.externalName("fstab") {
		t.Fatal("missing system config")
	}
	for _, n := range []string{"shadow", "passwd", "ssh/sshd_config", "secure.log", "another.conf", "subdir/hosts", "../hosts"} {
		if w.externalName(n) {
			t.Fatal(n)
		}
	}
}

func TestProjectRemoveVerifiedBackup(t *testing.T) {
	ctx := t.Context()
	root := testRoot(t, t.TempDir())
	if err := root.Mkdir("sub", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile("sub/a.txt", []byte("v1"), 0600); err != nil {
		t.Fatal(err)
	}
	w, err := openProject(ctx, root, false)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	a := Action{Tool: "remove", File: "project/sub/a.txt", Base: sum("v1")}
	if got := w.Perform(ctx, Action{Tool: "write", File: a.File, Base: a.Base, Text: "v2"}); got.Code != "ok" {
		t.Fatal(got)
	}
	if got := w.Perform(ctx, a); got.Code != "conflict" {
		t.Fatal(got)
	}
	a.Base = sum("v2")
	if got := w.Perform(ctx, a); got.Code != "ok" || got.Rev != a.Base {
		t.Fatal(got)
	}
	if got := w.Perform(ctx, a); got.Code != "conflict" {
		t.Fatal(got)
	}
	if got := w.Perform(ctx, Action{Tool: "list"}); got.Output != "" {
		t.Fatal(got)
	}
	dirs, e := os.ReadDir(root.Name())
	if e != nil {
		t.Fatal(e)
	}
	versions := map[string]bool{}
	for _, dir := range dirs {
		if strings.HasPrefix(dir.Name(), "Shadow-backup-") {
			b, e := root.ReadFile(dir.Name() + "/sub/a.txt")
			if e != nil {
				t.Fatal(e)
			}
			versions[string(b)] = true
		}
	}
	if !versions["v1"] || !versions["v2"] {
		t.Fatal(versions)
	}
}
