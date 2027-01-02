package notes

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"testing"
	"time"
)

func TestChangeSessionPermissions(t *testing.T) {
	ctx := t.Context()
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.WriteFile("a.txt", []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	set, err := openSet(ctx, root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer set.Close()
	live := &LiveFolders{}
	live.bind(ctx, set, nil)
	defer live.unbind()
	grants := []FolderGrant{{Path: root.Name(), Text: true}}
	apply := func(v LivePolicy) {
		t.Helper()
		plan, e := live.PrepareAccess(grants, v)
		if e != nil {
			t.Fatal(e)
		}
		plan.Commit()
	}
	act := func(a Action) Outcome { r, done := live.perform(ctx, a); done(); return r }
	tag := func() string { return set.roots[0].id }
	apply(LivePolicy{Project: true, Build: true, Media: true})
	upgraded := tag()
	w := set.roots[0].w
	if upgraded == "r1" || !w.project || !w.allowBuild || w.folder == nil {
		t.Fatal("project grant not applied")
	}
	if r := act(Action{Tool: "read", File: "@" + upgraded + "/project/a.txt"}); r.Output != "before" {
		t.Fatal(r)
	}
	if r := act(Action{Tool: "read", File: "@r1/project/a.txt"}); r.Code != "not_shared" {
		t.Fatal("retired id", r)
	}
	if _, err := live.PrepareAccess(grants, LivePolicy{Programs: true}); err == nil || tag() != upgraded {
		t.Fatal("invalid combination was accepted")
	}
	plan, err := live.PrepareAccess(grants, LivePolicy{})
	if err != nil {
		t.Fatal(err)
	}
	plan.Abort()
	if tag() != upgraded || !w.project {
		t.Fatal("aborted change applied")
	}
	apply(LivePolicy{Project: true, Programs: true})
	if tag() == upgraded || !set.roots[0].w.programs || set.roots[0].w.folder != nil || set.roots[0].w.allowBuild {
		t.Fatal("execution toggle failed")
	}
	pctx, cancel := context.WithCancel(ctx)
	task := &program{id: "test", cancel: cancel, done: make(chan struct{})}
	set.roots[0].w.process = task
	go func() { <-pctx.Done(); close(task.done) }()
	apply(LivePolicy{})
	if task.active() || set.roots[0].w.project || set.roots[0].w.programs {
		t.Fatal("revoke did not stop program")
	}
	if r := act(Action{Tool: "read", File: "@" + tag() + "/project/a.txt"}); r.Code == "ok" {
		t.Fatal("project remained readable")
	}
	if runtime.GOOS == "linux" {
		local := WithAdminRequests(ctx, func(context.Context, string, AdminAction) bool { return false }, func(string) {})
		apply(LivePolicy{AdminContext: local})
		if set.admin == nil {
			t.Fatal("request switch ignored")
		}
		admin := set.admin
		apply(LivePolicy{Project: true, Programs: true, AdminContext: local})
		if set.admin != admin || !set.roots[0].w.programs {
			t.Fatal("independent grants did not coexist")
		}
		var scope struct {
			Admin bool `json:"admin_requests"`
			Roots []struct {
				Process bool `json:"process"`
			} `json:"roots"`
		}
		if json.Unmarshal([]byte(set.scope().Output), &scope) != nil || !scope.Admin || len(scope.Roots) != 1 || !scope.Roots[0].Process {
			t.Fatal("scope failed to advertise both grants")
		}
		rootID := tag()
		apply(LivePolicy{Project: true, Programs: true})
		if set.admin != nil || !set.roots[0].w.programs || tag() != rootID {
			t.Fatal("admin revoke changed program grant")
		}
		apply(LivePolicy{Project: true, Programs: true, AdminContext: local})
		if set.admin == nil || set.admin == admin || tag() != rootID {
			t.Fatal("admin regrant changed program grant")
		}
		admin = set.admin
		apply(LivePolicy{Project: true, AdminContext: local})
		if set.admin != admin || set.roots[0].w.programs {
			t.Fatal("program revoke changed admin grant")
		}
		apply(LivePolicy{})
		if set.admin != nil {
			t.Fatal("request approval still active")
		}
	}
	grants = nil
	apply(LivePolicy{})
	var result struct {
		Hot   bool  `json:"hot_permissions"`
		Roots []any `json:"roots"`
	}
	if json.Unmarshal([]byte(set.scope().Output), &result) != nil || !result.Hot || result.Roots == nil || len(result.Roots) != 0 {
		t.Fatal("bad empty scope")
	}
}

func TestRetryCancellation(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	ctx = WithRetry(ctx, func(context.Context, string) bool { stop(); return true })
	if e := awaitRetry(ctx, errListen, time.Now().Add(time.Minute)); e != context.Canceled {
		t.Fatal(e)
	}
	called := false
	ctx = WithRetry(t.Context(), func(context.Context, string) bool { called = true; return true })
	if e := awaitRetry(ctx, errListen, time.Now().Add(-time.Second)); e != errExpired || called {
		t.Fatal(e)
	}
}
