package notes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProject(t *testing.T) {
	dir := t.TempDir()
	r, _ := os.OpenRoot(dir)
	defer r.Close()
	for name, body := range map[string]string{"main.py": "print('ok')", ".env": "foo", "secrets.json": "private", "doc.md": "test", "img.png": "abc"} {
		if e := r.WriteFile(name, []byte(body), 0644); e != nil {
			t.Fatal(e)
		}
	}
	os.Symlink("doc.md", filepath.Join(dir, "link.txt"))
	os.Symlink(t.TempDir(), filepath.Join(dir, "outside"))
	w, e := New(r, Project(false))
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	do := func(a Action) Outcome { return w.Perform(t.Context(), a) }
	if out := do(Action{Tool: "list"}); out.Output != "project/doc.md\nproject/main.py" {
		t.Fatal(out)
	}
	for _, name := range []string{"draft.txt", "/etc/passwd", "project/../x.py", "project/.env", "project/sub//x.py", "project/credentials.json", "project/link.txt", "project/outside/a.py", "project/x.txt\n", "project/a.exe"} {
		if out := do(Action{Tool: "write", File: name, Base: "new", Text: "hello"}); out.Code == "ok" {
			t.Fatal(name)
		}
	}
	if do(Action{Tool: "run", Preset: "build"}).Code != "denied" {
		t.Fatal("permission")
	}
	for _, name := range []string{"src/中文.py", "src/new.cpp", "sample.txt", "tests/test_x.py"} {
		if x := do(Action{Tool: "write", File: "project/" + name, Base: "new", Text: "test"}); x.Code != "ok" {
			t.Fatal(x)
		}
	}
	a := Action{Tool: "read", File: "project/main.py"}
	rev := do(a).Rev
	if rev != sum("print('ok')") {
		t.Fatal("read")
	}
	a.Tool = "write"
	a.Base = rev
	a.Text = "print(123)"
	if x := do(a); x.Code != "ok" {
		t.Fatal(x)
	}
	if x := do(a); x.Code != "conflict" {
		t.Fatal("stale", x)
	}
	if b, _ := r.ReadFile(w.backups + "/main.py"); string(b) != "print('ok')" {
		t.Fatal("backup")
	}
	if b, _ := r.ReadFile("main.py"); string(b) != "print(123)" {
		t.Fatal("commit")
	}
	if st, _ := r.Stat("main.py"); st.Mode().Perm() != 0644 {
		t.Fatal(st.Mode())
	}
	r.WriteFile("main.py", []byte("updated locally"), 0600)
	if x := do(Action{Tool: "read", File: "project/main.py"}); x.Code != "conflict" {
		t.Fatal("changed locally")
	}
}
func TestLinuxBuild(t *testing.T) {
	if os.Getenv("SHADOW_ISOLATED_TEST") != "1" {
		t.Skip("requires bubblewrap and user namespaces")
	}
	dir := t.TempDir()
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	root.WriteFile("test_case.py", []byte("import os, unittest\nclass Test(unittest.TestCase):\n def test_isolation(self):\n  self.assertFalse(os.path.exists('/etc/passwd'))\n  self.assertFalse(os.path.exists('.env'))\n  self.assertNotIn('SHADOW_ISOLATED_TEST',os.environ)\n  open('proof.txt','w').close()\n"), 0600)
	root.WriteFile(".env", []byte("private"), 0600)
	w, err := New(root, Project(true))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for _, kind := range []string{"build", "test"} {
		action := Action{Tool: "run", Preset: kind}
		out := w.Perform(t.Context(), action)
		if out.Code != "ok" {
			t.Fatal(out)
		}
		for w.busy() {
			time.Sleep(time.Millisecond * 50)
		}
		status := w.Perform(t.Context(), Action{Tool: "run", Preset: "job"})
		var report buildReport
		if json.Unmarshal([]byte(status.Output), &report) != nil || report.State != "passed" || report.Exit != 0 {
			t.Fatal(status)
		}
		if kind == "test" && !strings.Contains(report.Output, "Ran 1 test") {
			t.Fatal(report)
		}
		t.Logf("%+v", report)
	}
	if _, err := root.Stat("proof.txt"); !os.IsNotExist(err) {
		t.Fatal("test escaped")
	}
}
func TestCppMakeSandbox(t *testing.T) {
	if os.Getenv("SHADOW_ISOLATED_TEST") != "1" {
		t.Skip("requires g++, make, bubblewrap and user namespaces")
	}
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "Makefile"), []byte("all:\n\tg++ -std=c++20 main.cpp -o app\ntest: all\n\t./app\n"), 0600)
	os.WriteFile(filepath.Join(dir, "main.cpp"), []byte("#include <iostream>\nint main(){std::cout << \"shadow-ok\";}\n"), 0600)
	root, _ := os.OpenRoot(dir)
	defer root.Close()
	w, e := New(root, Project(true))
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	result := w.runJob(t.Context(), "test")
	if result.Exit != 0 || !strings.Contains(result.Output, "shadow-ok") {
		t.Fatalf("%+v", result)
	}
	if _, e := os.Stat(filepath.Join(dir, "app")); !os.IsNotExist(e) {
		t.Fatal("wrote artifact to source")
	}
	os.WriteFile(filepath.Join(dir, "main.cpp"), []byte("changed"), 0600)
	if result := w.runJob(t.Context(), "test"); result.State != "failed" {
		t.Fatal("stale source used")
	}
}
func TestLargeList(t *testing.T) {
	w := setup(t, nil)
	w.project = true
	for i := 0; i < 9000; i++ {
		w.docs[fmt.Sprintf("src/测试_%06d.cpp", i)] = "rev"
	}
	full := strings.Join(w.projectNames(), "\n")
	var data string
	for {
		r := w.Perform(t.Context(), Action{Tool: "list", Offset: int64(len(data))})
		if r.Code != "ok" || r.Rev != sum(full) || len(r.Output) > Frame || r.Output == "" {
			t.Fatal(r.Code)
		}
		data += r.Output
		if !r.More {
			break
		}
	}
	if data != full {
		t.Fatal("incomplete list")
	}
}
