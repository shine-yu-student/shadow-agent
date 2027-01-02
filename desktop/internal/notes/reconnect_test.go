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
