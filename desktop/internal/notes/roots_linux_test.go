package notes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testRoot(t *testing.T, dir string) *os.Root {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	return root
}
func TestFolderIdentities(t *testing.T) {
	base := t.TempDir()
	x := testRoot(t, base+"/a")
	y := testRoot(t, base+"/ab")
	below := testRoot(t, base+"/a/sub")
	if e := os.Symlink(base+"/a", base+"/alias"); e != nil {
		t.Fatal(e)
	}
	alias, e := os.OpenRoot(base + "/alias")
	if e != nil {
		t.Fatal(e)
	}
	defer alias.Close()
	if e = ValidateFolders([]Folder{{Root: x}, {Root: y}}); e != nil {
		t.Fatal(e)
	}
	for _, r := range []*os.Root{x, below, alias} {
		if ValidateFolders([]Folder{{Root: r}, {Root: x}}) == nil || ValidateFolders([]Folder{{Root: x}, {Root: r}}) == nil {
			t.Fatal("accepted overlap")
		}
	}
	if e = os.Rename(base+"/ab", base+"/moved"); e != nil {
		t.Fatal(e)
	}
	testRoot(t, base+"/ab")
	if ValidateFolders([]Folder{{Root: x}, {Root: y}}) == nil {
		t.Fatal("accepted replaced folder")
	}
}
func TestRootIsolationAndBatch(t *testing.T) {
	base := t.TempDir()
	x := testRoot(t, base+"/one/src")
	y := testRoot(t, base+"/two/src")
	z := testRoot(t, base+"/three/photos")
	put := func(r *os.Root, name, data string) {
		if e := r.WriteFile(name, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	put(x, "same.py", "left")
	put(y, "same.py", "right")
	put(z, "same.py", "hidden")
	put(z, "demo.png", "\x89PNG\r\n\x1a\nfixture")
	large := strings.Repeat("测试行\n", 40000)
	put(y, "big.md", large)
	ctx := WithFolders(WithMediaFolder(t.Context()), []Folder{{Root: y}, {Root: z, MediaOnly: true}})
	set, e := openSet(ctx, x, Project(false), nil)
	if e != nil {
		t.Fatal(e)
	}
	defer set.Close()
	do := func(a Action) Outcome { return set.Perform(ctx, a) }
	scope := do(Action{Tool: "run", Preset: "scope"})
	if strings.Contains(scope.Output, base) || strings.Count(scope.Output, "\"name\":\"src\"") < 2 || !strings.Contains(scope.Output, "\"id\":\"r3\"") {
		t.Fatal(scope)
	}
	for _, f := range []string{"project/same.py", "@r3/project/same.py", "@r4/project/same.py", "@r0/project/same.py", "@r1/@r2/project/same.py", "@r1/project/../same.py"} {
		if r := do(Action{Tool: "read", File: f}); r.Code == "ok" {
			t.Fatal(f, r)
		}
	}
	if o := do(Action{Tool: "run", File: "@r3/", Preset: "media"}); !strings.Contains(o.Output, "demo.png") {
		t.Fatal(o)
	}
	makeBatch := func(calls ...Action) Action {
		raw, _ := json.Marshal(calls)
		return Action{Tool: "batch", Text: string(raw)}
	}
	write := Action{Tool: "write", File: "@r2/project/same.py", Base: sum("right"), Text: "updated"}
	late := Action{Tool: "write", File: "@r1/project/later.py", Base: "new", Text: "skip"}
	var results []Outcome
	b := do(makeBatch(write, write, late))
	if json.Unmarshal([]byte(b.Output), &results) != nil || len(results) != 2 || results[0].Code != "ok" || results[1].Code != "conflict" {
		t.Fatal(b)
	}
	if _, e := x.Stat("later.py"); !os.IsNotExist(e) {
		t.Fatal("continued after failure")
	}
	for r, expected := range map[*os.Root]string{x: "left", y: "updated", z: "hidden"} {
		got, e := r.ReadFile("same.py")
		if e != nil || string(got) != expected {
			t.Fatal(expected, e)
		}
	}
	files, _ := filepath.Glob(base + "/two/src/Shadow-backup-*/same.py")
	if len(files) != 1 {
		t.Fatal(files)
	}
	if b, _ := os.ReadFile(files[0]); string(b) != "right" {
		t.Fatal("wrong backup")
	}
	page := do(makeBatch(Action{Tool: "read", File: "@r2/project/big.md"}, late))
	if !page.More {
		t.Fatal(page.Code)
	}
	body := page.Output
	if do(Action{Tool: "batch", Offset: 1, Base: page.Rev}).Code != "conflict" {
		t.Fatal("wrong offset")
	}
	var last Action
	for page.More {
		last = Action{Tool: "batch", Offset: int64(len(body)), Base: page.Rev}
		page = do(last)
		body += page.Output
	}
	if page.Rev != sum(body) || json.Unmarshal([]byte(body), &results) != nil || len(results) != 2 || results[0].Output != large || results[1].Code != "ok" {
		t.Fatal("invalid pages")
	}
	if do(last).Code != "conflict" {
		t.Fatal("replayed final page")
	}
	if do(makeBatch(makeBatch(write))).Code != "denied" {
		t.Fatal("nested batch")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if set.Perform(canceled, makeBatch(write)).Code != "stopped" {
		t.Fatal("cancel")
	}
}
