package notes

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fakeGrant(review AdminReview, hits *atomic.Int32) *adminSession {
	g := adminGrant{review: review, check: func(AdminAction) string { return "" }, run: func(context.Context, AdminAction) adminResult { hits.Add(1); return adminResult{State: "completed"} }}
	return newAdmin(context.WithValue(context.Background(), adminKey{}, g))
}
func checkReceipt(t *testing.T, o Outcome, state string) {
	t.Helper()
	var r adminReport
	if o.Code != "ok" || o.Rev != sum(o.Output) || json.Unmarshal([]byte(o.Output), &r) != nil || r.State != state {
		t.Fatalf("want %s got %+v", state, o)
	}
}
func TestAdminRestrictions(t *testing.T) {
	a := Action{Tool: "admin", File: nonce(16), Preset: "verify-admin"}
	ctx := context.Background()
	s := &workset{}
	if !a.Valid() || s.Perform(ctx, a).Code != "denied" || len(s.admin.catalog()) != 0 {
		t.Fatal("disabled")
	}
	data, _ := json.Marshal([]Action{a})
	if (Action{Tool: "batch", Text: string(data)}).Valid() {
		t.Fatal("nested admin")
	}
	for _, mutate := range []func(*Action){
		func(b *Action) { b.File = "@r1/" + b.File }, func(b *Action) { b.Preset = "shell" }, func(b *Action) { b.Text = "--args" },
		func(b *Action) { b.Base = "new" }, func(b *Action) { b.More = true }, func(b *Action) { b.Offset = 1 },
	} {
		b := a
		mutate(&b)
		if b.Valid() {
			t.Fatal(b)
		}
	}
	op, _ := adminLookup("verify-admin")
	op.command += " extra"
	if runAdmin(ctx, op).Reason != "unknown_action" {
		t.Fatal("non-catalog command")
	}
}
func TestAdminOnce(t *testing.T) {
	ctx := context.Background()
	var hits, reviews atomic.Int32
	gate := make(chan struct{})
	d := fakeGrant(func(ctx context.Context, _ string, _ AdminAction) bool {
		reviews.Add(1)
		select {
		case <-gate:
			return true
		case <-ctx.Done():
			return false
		}
	}, &hits)
	s := &workset{admin: d}
	defer s.Close()
	a := Action{Tool: "admin", File: nonce(16), Preset: "verify-admin"}
	checkReceipt(t, s.Perform(ctx, a), "review")
	checkReceipt(t, s.Perform(ctx, a), "review")
	b := a
	b.Preset = "flush-dns"
	if s.Perform(ctx, b).Code != "conflict" {
		t.Fatal("ID rebound")
	}
	b.File = nonce(16)
	if s.Perform(ctx, b).Code != "conflict" {
		t.Fatal("concurrent review")
	}
	if hits.Load() != 0 {
		t.Fatal("ran before review")
	}
	close(gate)
	select {
	case <-d.done:
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
	checkReceipt(t, s.Perform(ctx, a), "completed")
	a.Preset = "status"
	checkReceipt(t, s.Perform(ctx, a), "completed")
	if hits.Load() != 1 || reviews.Load() != 1 {
		t.Fatal("repeated")
	}
}
func TestAdminStop(t *testing.T) {
	for _, mode := range []string{"declined", "cancelled", "disconnect", "expired", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			var hits atomic.Int32
			ctx := context.Background()
			if mode == "expired" {
				var stop context.CancelFunc
				ctx, stop = context.WithTimeout(ctx, 20*time.Millisecond)
				defer stop()
			}
			d := fakeGrant(func(c context.Context, _ string, _ AdminAction) bool {
				if mode == "declined" {
					return false
				}
				<-c.Done()
				return true
			}, &hits)
			defer d.close()
			a := Action{Tool: "admin", File: nonce(16), Preset: "flush-dns"}
			if mode == "unavailable" {
				d.grant.check = func(AdminAction) string { return "pkexec_unavailable" }
				checkReceipt(t, d.handle(ctx, a), mode)
				return
			}
			checkReceipt(t, d.handle(ctx, a), "review")
			expected := mode
			if mode == "cancelled" {
				a.Preset = "cancel"
				d.handle(ctx, a)
			}
			if mode == "disconnect" {
				d.close()
				expected = "cancelled"
			}
			select {
			case <-d.done:
			case <-time.After(time.Second):
				t.Fatal("pending")
			}
			a.Preset = "status"
			checkReceipt(t, d.handle(context.Background(), a), expected)
			if hits.Load() != 0 {
				t.Fatal("ran after stop")
			}
		})
	}
}
func TestAdminOutput(t *testing.T) {
	b := &adminBuffer{}
	b.Write([]byte("GPU error: PRIVATE\nUSB: PRIVATE\n"))
	r := adminOutput("kernel-warnings", b)
	raw, _ := json.Marshal(r)
	if r.Counts["graphics"] != 1 || r.Counts["usb"] != 1 || strings.Contains(string(raw), "PRIVATE") {
		t.Fatal("unexpected summary")
	}
	if adminOutput("verify-admin", b).State != "failed" {
		t.Fatal("accepted wrong UID")
	}
	b.Write(make([]byte, 2<<20))
	if !b.truncated || len(b.data) != 1<<20 {
		t.Fatal("unbounded buffer")
	}
}
