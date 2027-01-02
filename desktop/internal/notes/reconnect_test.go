package notes

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"
	"time"
)

type retryTransport func(*http.Request) (*http.Response, error)

func (f retryTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Lose the first acknowledgement, then exercise the real signed device loop.
// No sockets, credentials or host projects are needed.
func TestResumePreservesReceipt(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		t.Run(map[bool]string{false: "unchanged", true: "permission_changed"}[revoke], func(t *testing.T) {
			host := "https://unit.example.org"
			pub, priv, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			work := hex.EncodeToString(pub)
			token, ticket := nonce(32), nonce(32)
			path := t.TempDir()
			dir, err := os.OpenRoot(path)
			if err != nil {
				t.Fatal(err)
			}
			defer dir.Close()
			zero := 0
			j := &job{Op: "call", Ticket: ticket, Nonce: nonce(16), Seq: &zero, At: time.Now().Unix(), Action: Action{Tool: "write", File: "project/result.txt", Base: "new", Text: "only once"}}
			j.Proof = hex.EncodeToString(ed25519.Sign(priv, callBytes(host, j)))
			var opens, replies, operations, recovered, attempts int
			var first []byte
			client := &http.Client{Transport: retryTransport(func(req *http.Request) (*http.Response, error) {
				reply := func(v envelope) (*http.Response, error) {
					v.V = 12
					data, _ := json.Marshal(v)
					return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
				}
				if req.Method == "GET" {
					return reply(envelope{Status: "ready", Pairing: 1, Live: true})
				}
				b, _ := io.ReadAll(req.Body)
				var msg struct {
					Op, Ticket string
					Seq        int
					Result     Outcome
				}
				if json.Unmarshal(b, &msg) != nil {
					return nil, errors.New("bad body")
				}
				if msg.Op != "open" && (msg.Ticket != ticket || req.Header.Get("Authorization") != "Bearer "+token) {
					t.Error("changed grant")
				}
				switch msg.Op {
				case "open":
					opens++
					return reply(envelope{Status: "open", Work: work, Ticket: ticket, Device: token, Live: true, Expires: time.Now().Add(5 * time.Minute).UnixMilli()})
				case "listen":
					if msg.Seq == 0 {
						return reply(envelope{Status: "task", Job: j})
					}
					if msg.Seq != 1 {
						t.Error("wrong resumed sequence")
					}
					return &http.Response{StatusCode: 410, Body: http.NoBody}, nil
				case "reply":
					replies++
					if msg.Result.Code != "ok" {
						t.Error("operation was repeated", msg.Result.Code)
					}
					if replies == 1 {
						first = b
						return nil, io.ErrUnexpectedEOF
					}
					if !bytes.Equal(b, first) {
						t.Error("receipt changed")
					}
					return reply(envelope{Status: "delivered"})
				case "cancel":
					return reply(envelope{Status: "cancelled"})
				}
				return nil, errors.New("unexpected operation")
			})}
			live := &LiveFolders{}
			ctx := WithLiveFolders(t.Context(), live)
			ctx = WithRetry(ctx, func(context.Context, string) bool {
				attempts++
				if revoke {
					p, e := live.Prepare(nil)
					if e != nil {
						t.Fatal(e)
					}
					p.Commit()
				}
				return true
			})
			ch := channel{host, work, client}
			e := ch.session(ctx, nonce(32), time.Now().Unix()+500, dir, Project(false), func(ev Event) {
				if ev.Stage == "local" {
					operations++
				}
				if ev.Stage == "resumed" {
					recovered++
				}
			})
			b, readErr := dir.ReadFile("result.txt")
			if e == nil || readErr != nil || string(b) != "only once" || opens != 1 || attempts != 1 || operations != 1 || replies != 1+recovered || recovered != map[bool]int{true: 0, false: 1}[revoke] {
				t.Fatal(e, readErr, opens, attempts, replies, operations, recovered)
			}
		})
	}
}

// Waiting for the next idle retry does not require the user's presence. The
// callback still permits immediate Retry or an explicit Stop. No comparable
// automatic path exists for a potentially already executed action's receipt.
func TestConfigurableIdleRetryAndLease(t *testing.T) {
	ctx := t.Context()
	if idleRetryDelay(ctx) != time.Minute {
		t.Fatal("wrong default")
	}
	seconds := 120
	ctx = WithIdleRetryDelay(ctx, func() time.Duration { return time.Duration(seconds) * time.Second })
	if idleRetryDelay(ctx) != 2*time.Minute {
		t.Fatal("not configurable")
	}
	seconds = 5
	if idleRetryDelay(ctx) != 5*time.Second {
		t.Fatal("not refreshed")
	}
	seconds = 1
	if idleRetryDelay(ctx) != time.Minute {
		t.Fatal("invalid value did not fall back")
	}
	now := time.Now().Truncate(time.Millisecond)
	exp := now.Add(4 * time.Hour)
	if got := renewedExpiry(now, exp.UnixMilli()); !got.Equal(exp) {
		t.Fatal(got)
	}
	if got := reconnectDeadline(now, exp, 30*time.Minute); !got.Equal(exp) {
		t.Fatal("configured lease was capped", got)
	}
	if got := reconnectDeadline(now, time.Time{}, 30*time.Minute); !got.Equal(now.Add(30 * time.Minute)) {
		t.Fatal("old relay fallback", got)
	}
	if !renewedExpiry(now, now.Add(25*time.Hour).UnixMilli()).IsZero() || !renewedExpiry(now, now.Add(-time.Second).UnixMilli()).IsZero() {
		t.Fatal("unbounded or expired acknowledgement")
	}
}

func TestIdleRetryPolicy(t *testing.T) {
	until := time.Now().Add(time.Minute)
	calls := 0
	ctx := WithRetry(t.Context(), func(wait context.Context, reason string) bool {
		calls++
		got, ok := IdleRetryDeadline(wait)
		if !ok || !got.Equal(until) || reason != errListen.Error() {
			t.Fatalf("unexpected idle retry metadata: %v %v", got, ok)
		}
		<-wait.Done()
		return false // same behavior as GTK when the 30-second timer fires
	})
	if err := awaitIdleRetry(ctx, errListen, until, 5*time.Millisecond); err != nil || calls != 1 {
		t.Fatal("idle timer should retry", err, calls)
	}
	if err := awaitIdleRetry(ctx, errReply, until, time.Millisecond); err != errReply || calls != 1 {
		t.Fatal("receipt must not auto-retry", err, calls)
	}
	if err := awaitIdleRetry(ctx, errListen, time.Now().Add(-time.Millisecond), time.Millisecond); err != errExpired || calls != 1 {
		t.Fatal("expired grace must not retry", err, calls)
	}

	manual := WithRetry(t.Context(), func(context.Context, string) bool { return true })
	if err := awaitIdleRetry(manual, errListen, until, time.Second); err != nil {
		t.Fatal("manual retry should work", err)
	}
	refused := WithRetry(t.Context(), func(context.Context, string) bool { return false })
	if err := awaitIdleRetry(refused, errListen, until, time.Second); err != errListen {
		t.Fatal("explicit refusal must stop", err)
	}

	stopping, stop := context.WithCancel(t.Context())
	defer stop()
	stopping = WithRetry(stopping, func(context.Context, string) bool { stop(); return false })
	if err := awaitIdleRetry(stopping, errListen, until, time.Second); err != context.Canceled {
		t.Fatal("local disconnect must win", err)
	}
}

// Exercise the real idle-listen retry loop. Reconnect only by resubscribing
// with the original grant and sequence; a definite server expiration ends the
// session rather than opening a new grant or emitting a task.
func TestIdleRetryUsesSameGrant(t *testing.T) {
	host := "https://unit.example.org"
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	work := hex.EncodeToString(pub)
	token, ticket := nonce(32), nonce(32)
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	var opens, listens, cancels, attempts, recovered int
	client := &http.Client{Transport: retryTransport(func(req *http.Request) (*http.Response, error) {
		reply := func(v envelope) (*http.Response, error) {
			v.V = 12
			data, _ := json.Marshal(v)
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data)), Header: http.Header{"Content-Type": []string{"application/json"}}}, nil
		}
		if req.Method == "GET" {
			return reply(envelope{Status: "ready", Pairing: 1, Live: true})
		}
		var msg struct {
			Op, Ticket string
			Seq        int
		}
		if json.NewDecoder(req.Body).Decode(&msg) != nil {
			return nil, errors.New("invalid request")
		}
		if msg.Op != "open" && (msg.Ticket != ticket || req.Header.Get("Authorization") != "Bearer "+token) {
			t.Error("changed grant")
		}
		switch msg.Op {
		case "open":
			opens++
			return reply(envelope{Status: "open", Work: work, Ticket: ticket, Device: token, Live: true, Expires: time.Now().Add(5 * time.Minute).UnixMilli()})
		case "listen":
			listens++
			if msg.Seq != 0 || cancels != 0 {
				t.Error("changed sequence or premature cancellation", msg.Seq, cancels)
			}
			if listens <= 4 {
				return nil, io.ErrUnexpectedEOF
			}
			if listens == 5 {
				return reply(envelope{Status: "waiting"})
			}
			return &http.Response{StatusCode: 410, Body: http.NoBody}, nil
		case "cancel":
			cancels++
			return reply(envelope{Status: "cancelled"})
		default:
			t.Error("unexpected work from idle retry", msg.Op)
			return nil, errors.New("unexpected operation")
		}
	})}
	ctx := WithRetry(t.Context(), func(wait context.Context, reason string) bool {
		attempts++
		if _, ok := IdleRetryDeadline(wait); !ok || reason != errListen.Error() {
			t.Error("not an idle retry")
		}
		return true // exercise the same grant retry immediately rather than wait 30s
	})
	ch := channel{host, work, client}
	err = ch.session(ctx, nonce(32), time.Now().Unix()+500, dir, Project(false), func(ev Event) {
		if ev.Stage == "resumed" {
			recovered++
		}
		if ev.Stage == "local" {
			t.Error("idle recovery executed an action")
		}
	})
	if err == nil || opens != 1 || listens != 6 || cancels != 1 || attempts != 1 || recovered != 1 {
		t.Fatal(err, opens, listens, cancels, attempts, recovered)
	}
}
