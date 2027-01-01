package notes

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"shadow.local/agent/internal/desk"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 {
		switch os.Args[1] {
		case "--version":
			fmt.Println(desk.Version)
			return
		case "--text-stats", "--sort-lines":
			if Filter(os.Args[1], os.Stdin, os.Stdout) != nil {
				os.Exit(1)
			}
			return
		}
	}
	os.Exit(m.Run())
}
func setup(t *testing.T, snapshot *string) *Workspace {
	t.Helper()
	parent, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	var selected *Snapshot
	if snapshot != nil {
		selected = FromText(*snapshot)
	}
	w, err := New(parent, selected)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	return w
}
func TestFileCycleAndCommands(t *testing.T) {
	ctx := t.Context()
	w := setup(t, nil)
	text := "猫\r\na b\n"
	if r := w.Perform(ctx, Action{Tool: "read", File: Input}); r.Code != "not_shared" {
		t.Fatal(r)
	}
	rev := w.Perform(ctx, Action{Tool: "write", File: Draft, Text: text, Base: "new"})
	if rev.Code != "ok" || rev.Rev != sum(text) {
		t.Fatal(rev)
	}
	if r := w.Perform(ctx, Action{Tool: "read", File: Draft}); r.Output != text || r.Rev != rev.Rev {
		t.Fatal(r)
	}
	if r := w.Perform(ctx, Action{Tool: "list"}); r.Output != Draft {
		t.Fatal(r)
	}
	for _, p := range []struct{ name, file, want string }{
		{"version", "", desk.Version + "\n"}, {"stats", Draft, "{\"bytes\":9,\"characters\":7,\"words\":3,\"lines\":2}\n"},
		{"sort", Draft, "a b\n猫\n"},
	} {
		r := w.Perform(ctx, Action{Tool: "run", File: p.file, Preset: p.name})
		if r.Code != "ok" || r.Exit != 0 || r.Output != p.want {
			t.Errorf("%s: %+v", p.name, r)
		}
	}
	if r := w.Perform(ctx, Action{Tool: "write", File: Draft, Base: rev.Rev, Text: "updated"}); r.Code != "ok" {
		t.Fatal(r)
	}
	for _, base := range []string{"new", rev.Rev} {
		if r := w.Perform(ctx, Action{Tool: "write", File: Draft, Base: base, Text: "stale"}); r.Code != "conflict" {
			t.Fatal(r)
		}
	}
	if r := w.Perform(ctx, Action{Tool: "read", File: Draft}); r.Output != "updated" {
		t.Fatal(r)
	}
}
func TestPrivateAndLocallyEditedFiles(t *testing.T) {
	text := "selected"
	w := setup(t, &text)
	ctx := t.Context()
	if r := w.Perform(ctx, Action{Tool: "read", File: Input}); r.Output != text {
		t.Fatal(r)
	}
	if r := w.Perform(ctx, Action{Tool: "write", File: Draft, Base: "new", Text: "x"}); r.Code != "ok" {
		t.Fatal(r)
	}
	for _, file := range []string{Input, Draft, Result, "unlisted.txt"} {
		if err := os.WriteFile(filepath.Join(w.root.Name(), file), []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range []Action{
		{Tool: "read", File: Input}, {Tool: "read", File: Draft}, {Tool: "run", File: Draft, Preset: "stats"},
		{Tool: "write", File: Draft, Base: sum("x")}, {Tool: "write", File: Result, Base: "new"},
	} {
		if r := w.Perform(ctx, a); r.Code != "conflict" || r.Output != "" || r.Rev != "" {
			t.Fatal(a, r)
		}
	}
	if r := w.Perform(ctx, Action{Tool: "list"}); r.Output != Input+"\n"+Draft {
		t.Fatal(r)
	}
	for _, file := range []string{Input, Draft, Result, "unlisted.txt"} {
		got, e := os.ReadFile(filepath.Join(w.root.Name(), file))
		if e != nil || string(got) != "private" {
			t.Fatal(file, e)
		}
	}
	if e := w.root.Remove(Draft); e != nil {
		t.Fatal(e)
	}
	if r := w.Perform(ctx, Action{Tool: "read", File: Draft}); r.Code != "conflict" {
		t.Fatal(r)
	}
	if e := os.Symlink("unlisted.txt", filepath.Join(w.root.Name(), Draft)); e == nil {
		if r := w.Perform(ctx, Action{Tool: "read", File: Draft}); r.Code != "conflict" || r.Output != "" {
			t.Fatal(r)
		}
	}
}
func TestDenyActionsAndStop(t *testing.T) {
	w := setup(t, nil)
	if !TextOK(strings.Repeat("a", 4096)) {
		t.Fatal("size boundary")
	}
	for _, a := range []Action{
		{Tool: "write", File: Input, Base: "new"}, {Tool: "read", File: "../draft.txt"},
		{Tool: "read", File: "/draft.txt"}, {Tool: "run", Preset: "shell"},
		{Tool: "run", Preset: "sort", File: "../input.txt"}, {Tool: "run", Preset: "version", Text: "arg"},
		{Tool: "list", File: Input}, {Tool: "write", File: Draft, Base: "new", Text: "a\x00"},
		{Tool: "write", File: Draft, Base: "new", Text: strings.Repeat("猫", Frame/3+1)},
		{Tool: "write", File: Draft, Base: "new", Text: "\xff"}, {Tool: "write", File: Result},
	} {
		if r := w.Perform(t.Context(), a); r.Code != "denied" {
			t.Fatal(r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if r := w.Perform(ctx, Action{Tool: "write", File: Draft, Base: "new"}); r.Code != "stopped" {
		t.Fatal(r)
	}
	if r := w.Perform(t.Context(), Action{Tool: "list"}); r.Output != "" {
		t.Fatal(r)
	}
}
func TestSignedJobIsBoundToSessionAndContent(t *testing.T) {
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	c := channel{host: "https://test-probe.vercel.app", peer: hex.EncodeToString(pub)}
	i := 0
	now := time.Now().Unix()
	j := &job{Op: "call", Ticket: nonce(32), Seq: &i, At: now, Nonce: nonce(16), Action: Action{Tool: "write", File: Result, Base: "new", Text: "original"}}
	sign := func() { j.Proof = hex.EncodeToString(ed25519.Sign(key, callBytes(c.host, j))) }
	sign()
	if !c.accept(j.Ticket, 0, j, now) {
		t.Fatal("valid call rejected")
	}
	if c.accept(j.Ticket, 1, j, now) || c.accept(nonce(32), 0, j, now) || c.accept(j.Ticket, 0, j, now+76) {
		t.Fatal("replayed call")
	}
	j.Action.Text = "modified"
	if c.accept(j.Ticket, 0, j, now) {
		t.Fatal("modified text")
	}
	i = -1
	sign()
	if c.accept(j.Ticket, i, j, now) {
		t.Fatal("negative sequence")
	}
	i = 0
	j.Action.File = Input
	sign()
	if c.accept(j.Ticket, 0, j, now) {
		t.Fatal("signed write to read-only snapshot")
	}
}
