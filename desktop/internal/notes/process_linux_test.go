package notes

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestProcessScopeAndFormat(t *testing.T) {
	root := testRoot(t, t.TempDir())
	s, e := openSet(t.Context(), root, Project(false), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	a := Action{Tool: "process", File: nonce(16), Preset: "start", Text: `["true"]`}
	if !a.Valid() || s.Perform(t.Context(), a).Code != "denied" {
		t.Fatal("project editing alone must not allow programs")
	}
	for _, bad := range []string{`[]`, `[""]`, `["echo",null]`, `["a\u0000b"]`, `{"a":1}`, `["` + strings.Repeat("a", 16384) + `"]`} {
		a.Text = bad
		if a.Valid() {
			t.Fatal("malformed argv accepted")
		}
	}
	a.Preset = "cancel"
	a.Text = "x"
	if a.Valid() {
		t.Fatal("cancel accepted a payload")
	}
	var l programLog
	if n, e := l.Write(make([]byte, 10250)); n != 10250 || e != nil || len(l.data) != 9600 || !l.truncated {
		t.Fatal("output cap")
	}
}
func TestProcessLiveProject(t *testing.T) {
	if os.Getenv("SHADOW_ISOLATED_TEST") != "1" {
		t.Skip("requires user namespaces")
	}
	parent := t.TempDir()
	root := testRoot(t, parent+"/work")
	other := testRoot(t, parent+"/other")
	ctx := WithProjectPrograms(WithFolders(t.Context(), []Folder{{Root: other, MediaOnly: true}}))
	ctx = WithReceivers(ctx, other)
	s, e := openSet(ctx, root, Project(false), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if s != nil {
			s.Close()
		}
	}()
	cmd, _ := json.Marshal([]string{"python3", "-c", `import os, sys
assert os.getcwd() == '/work'
assert os.getenv("HOME") == '/tmp/home'
assert not any(x in os.environ for x in ('DISPLAY','WAYLAND_DISPLAY','PROBE_KEY'))
assert not os.path.exists(sys.argv[1])
assert not os.path.exists('/run/user')
assert not os.path.exists('/etc/passwd')
with open("out.txt","a") as f: f.write("done")
print("ok")
print("err",file=sys.stderr)
`, parent})
	a := Action{Tool: "process", File: "@r2/" + nonce(16), Preset: "start", Text: string(cmd)}
	if r := s.Perform(ctx, a); r.Code != "denied" {
		t.Fatal(r)
	}
	a.File = "@r1/" + nonce(16)
	if r := s.Perform(ctx, a); r.Code != "ok" {
		t.Fatal(r)
	}
	p := s.roots[0].w.process
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		t.Fatal("timeout")
	}
	if p.result.Exit != 0 || p.result.State != "passed" || p.result.Stdout != "ok\n" || p.result.Stderr != "err\n" {
		t.Fatal(p.result)
	}
	if r := s.Perform(ctx, a); r.Code != "ok" || s.roots[0].w.process != p {
		t.Fatal("duplicate execution", r)
	}
	if b, e := os.ReadFile(parent + "/work/out.txt"); e != nil || string(b) != "done" {
		t.Fatal("live write", e)
	}
	a.Text = `["sleep","60"]`
	if r := s.Perform(ctx, a); r.Code != "conflict" {
		t.Fatal(r)
	}
	a.File = "@r1/" + nonce(16)
	if r := s.Perform(ctx, a); r.Code != "ok" {
		t.Fatal(r)
	}
	p = s.roots[0].w.process
	time.Sleep(100 * time.Millisecond)
	if !p.active() {
		t.Fatal(p.result)
	}
	start := time.Now()
	s.Close()
	s = nil
	if p.active() || p.result.State != "stopped" || time.Since(start) > 4*time.Second {
		t.Fatal("disconnect did not stop program")
	}
}
