package notes

import (
	"context"
	"encoding/json"
	"shadow.local/agent/internal/desk"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProposalRoundTrip(t *testing.T) {
	args := []string{"/usr/bin/printf", "", "a'b", "a b", "图片 😀", "foo\"bar", "a\\b", "a'b\"c"}
	raw, _ := json.Marshal(args)
	p, ok := ParseProposal(string(raw))
	got, e := desk.Parse(p.Line)
	if !ok || e != nil || !slices.Equal(got, args) {
		t.Fatal(p, got, e)
	}
	for _, bad := range []string{"[]", "null", "[null]", "[\"uname\"]", "[\"/usr/bin/../bin/id\"]", "[\"/usr/bin/id\",null]", "[\"/usr/bin/id\",\"\\u202e\"]", "[\"/usr/bin/id\",\"\\n\"]", string(raw) + strings.Repeat(" ", 4096)} {
		if _, ok := ParseProposal(bad); ok {
			t.Fatal("bad text accepted")
		}
	}
}
func TestProposalCannotExecute(t *testing.T) {
	var calls, imports atomic.Int32
	ctx := context.Background()
	d := fakeGrant(func(context.Context, string, AdminAction) bool { calls.Add(1); return true }, &calls)
	defer d.close()
	a := Action{Tool: "admin", Preset: "propose", File: nonce(16), Text: "[\"/usr/bin/uname\",\"-r\"]"}
	if d.handle(ctx, a).Code != "denied" {
		t.Fatal("device did not opt in")
	}
	d.preview = func(ctx context.Context, id string, p Proposal) bool {
		imports.Add(1)
		return p.Line == "/usr/bin/uname '-r'"
	}
	checkReceipt(t, d.handle(ctx, a), "review")
	select {
	case <-d.done:
	case <-time.After(time.Second):
		t.Fatal("pending")
	}
	out := d.handle(ctx, a)
	checkReceipt(t, out, "imported")
	if !strings.Contains(out.Output, sum(a.Text)) || strings.Contains(out.Output, "uname") {
		t.Fatal(out)
	}
	changed := a
	changed.Text = "[\"/usr/bin/uname\",\"-m\"]"
	if d.handle(ctx, changed).Code != "conflict" {
		t.Fatal("ID collision")
	}
	changed.File = nonce(16)
	checkReceipt(t, d.handle(ctx, changed), "review")
	<-d.done
	checkReceipt(t, d.handle(ctx, changed), "declined")
	if calls.Load() != 0 || imports.Load() != 2 {
		t.Fatal("draft triggered execution or repeated import")
	}
}
