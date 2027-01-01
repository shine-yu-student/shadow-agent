package probe

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"shadow.local/agent/internal/desk"
	"shadow.local/agent/internal/diagnostic"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println(desk.Version)
		return
	}
	os.Exit(m.Run())
}
func hexrand(n int) string { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func challenge(key ed25519.PrivateKey, host, ticket string, n int) reply {
	m := reply{V: 7, Status: "challenge", At: time.Now().Unix(), Seq: &n, Nonce: hexrand(16)}
	data := fmt.Sprintf("shadow-check-work/v2\n%s\nexchange\n%d\n%s\n%d\n%s", host, m.At, ticket, n, m.Nonce)
	m.Proof = hex.EncodeToString(ed25519.Sign(key, []byte(data)))
	return m
}
func TestChallengeBinding(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	c := client{"https://unit.example.org", hex.EncodeToString(pub), nil}
	ticket := hexrand(32)
	m := challenge(priv, "https://unit.example.org", ticket, 0)
	now := time.Now()
	if !verify(c, ticket, 0, m, now) {
		t.Fatal("valid signature")
	}
	if verify(c, ticket, 1, m, now) || verify(c, hexrand(32), 0, m, now) || verify(c, ticket, 0, m, now.Add(92*time.Second)) {
		t.Fatal("replay")
	}
	m.Nonce = hexrand(16)
	if verify(c, ticket, 0, m, now) {
		t.Fatal("changed nonce")
	}
}
func TestPairBeforeSecret(t *testing.T) {
	var leaked bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" {
			leaked = true
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"v":7,"version":"0.7.0","status":"configured","peer":"wrong"}`)
	}))
	defer s.Close()
	c := client{s.URL, hexrand(32), s.Client()}
	err := c.session(context.Background(), hexrand(32), nil, nil)
	if err == nil || leaked {
		t.Fatal(err, leaked)
	}
}
func TestRejectAndCancel(t *testing.T) {
	for _, kind := range []string{"forged", "failed", "interrupt", "extra"} {
		t.Run(kind, func(t *testing.T) {
			pub, priv, _ := ed25519.GenerateKey(rand.Reader)
			peer := hex.EncodeToString(pub)
			ticket, device, secret := hexrand(32), hexrand(32), hexrand(32)
			fp := fmt.Sprintf("%x", sha256.Sum256([]byte(peer)))[:12]
			cancelled := make(chan bool, 1)
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				send := func(m map[string]any) { m["v"] = 7; json.NewEncoder(w).Encode(m) }
				if r.Method == "GET" {
					send(map[string]any{"version": "0.7.0", "status": "configured", "peer": fp})
					return
				}
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					return
				}
				op := body["op"]
				token := device
				if op == "open" {
					token = secret
				}
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("wrong authorization")
				}
				switch op {
				case "open":
					send(map[string]any{"status": "open", "ticket": ticket, "device": device, "expires": time.Now().Add(time.Minute).UnixMilli(), "work": peer})
				case "listen":
					if kind == "interrupt" {
						cancel()
						return
					}
					m := challenge(priv, r.Header.Get("Origin"), ticket, 0)
					if kind == "forged" {
						m.Proof = hexrand(64)
					}
					if kind == "extra" {
						send(map[string]any{"status": "challenge", "nonce": m.Nonce, "seq": 0, "at": m.At, "proof": m.Proof, "unexpected": true})
						return
					}
					json.NewEncoder(w).Encode(m)
				case "cancel":
					cancelled <- true
					send(map[string]any{"status": "cancelled"})
				default:
					t.Error("unexpected outgoing operation", op)
				}
			}))
			defer s.Close()
			called := false
			c := client{s.URL, peer, s.Client()}
			err := c.session(ctx, secret, func(context.Context) (diagnostic.Receipt, error) {
				called = true
				return diagnostic.Receipt{}, errors.New("self-check failed")
			}, func(Event) {})
			if err == nil || called != (kind == "failed") || len(cancelled) != 1 {
				t.Fatal(err, called, len(cancelled))
			}
		})
	}
}

// In tests only, route the fake domain to the v0.7 reference service on loopback.
type localTransport struct{ dest *url.URL }

func (l localTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	copy := r.Clone(r.Context())
	copy.URL.Scheme = l.dest.Scheme
	copy.URL.Host = l.dest.Host
	return (&http.Transport{DisableKeepAlives: true}).RoundTrip(copy)
}
func TestAgainstV07(t *testing.T) {
	file := os.Getenv("SHADOW_V07_TEST_SERVER")
	if file == "" {
		t.Skip("set SHADOW_V07_TEST_SERVER to the v0.7 tests/server.mjs")
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	peer := hex.EncodeToString(pub)
	secret := hexrand(32)
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", file)
	cmd.Env = append(os.Environ(), "TEST_PROBE_KEY="+secret, "TEST_PUBLIC_KEY="+peer, "SPLIT=1")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	reader := bufio.NewReader(out)
	address, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	dest, err := url.Parse(strings.TrimSpace(address))
	if err != nil || dest.Hostname() != "127.0.0.1" {
		t.Fatal("expected localhost")
	}
	const host = "https://test-probe.vercel.app"
	httpc := &http.Client{Transport: localTransport{dest}}
	c := client{host, peer, httpc}
	dir, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	events := make(chan Event, 12)
	done := make(chan error, 1)
	steps := 0
	go func() {
		done <- c.session(ctx, secret, func(x context.Context) (diagnostic.Receipt, error) {
			return desk.Measure(x, dir, func(int, diagnostic.Receipt) { steps++ })
		}, func(e Event) { events <- e })
	}()
	select {
	case <-events:
	case e := <-done:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	call := func(body map[string]any) map[string]any {
		ts := time.Now().Unix()
		field := func(name string) string {
			if v, ok := body[name]; ok {
				return fmt.Sprint(v)
			}
			return ""
		}
		data := strings.Join([]string{"shadow-check-work/v2", host, field("op"), strconv.FormatInt(ts, 10), field("ticket"), field("seq"), field("nonce")}, "\n")
		body["proof"] = hex.EncodeToString(ed25519.Sign(priv, []byte(data)))
		body["at"] = ts
		raw, _ := json.Marshal(body)
		req, _ := http.NewRequestWithContext(ctx, "POST", host+"/api/probe", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		resp, e := httpc.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		defer resp.Body.Close()
		var result map[string]any
		if json.NewDecoder(resp.Body).Decode(&result) != nil || resp.StatusCode != 200 {
			t.Fatal(resp.StatusCode, result["status"])
		}
		return result
	}
	initial := call(map[string]any{"op": "discover"})
	if initial["status"] != "open" {
		t.Fatal("discovery failed")
	}
	detailed := initial["checks"] == float64(1)
	if os.Getenv("SHADOW_EXPECT_CHECKS") == "1" && !detailed {
		t.Fatal("missing diagnostic support")
	}
	devicePub, _ := hex.DecodeString(initial["pub"].(string))
	ticket := initial["ticket"].(string)
	for i := 0; i < Rounds; i++ {
		nonce := hexrand(16)
		m := call(map[string]any{"op": "exchange", "ticket": ticket, "seq": i, "nonce": nonce})
		if m["status"] != "signed" || m["nonce"] != nonce || m["seq"] != float64(i) {
			t.Fatal("reply mismatch")
		}
		if i == 0 && detailed {
			var r diagnostic.Receipt
			b, _ := json.Marshal(m["check"])
			if e := json.Unmarshal(b, &r); e != nil || !r.Valid() || !r.OK() {
				t.Fatal("missing or failed report", e)
			}
			proof, _ := m["checkSig"].(string)
			sig, e := hex.DecodeString(proof)
			if e != nil || !ed25519.Verify(devicePub, r.Payload(host, ticket, i, nonce), sig) {
				t.Fatal("report signature")
			}
		} else if m["check"] != nil || m["checkSig"] != nil {
			t.Fatal("unexpected report")
		}
		sig, _ := hex.DecodeString(m["signature"].(string))
		buf, _ := hex.DecodeString(ticket + nonce)
		payload := append([]byte("shadow-pages-check/v2\x00"), byte(i))
		payload = append(payload, buf...)
		if !ed25519.Verify(devicePub, payload, sig) {
			t.Fatal("bad signature")
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if steps != 4 || len(events) != Rounds {
		t.Fatal("count", steps, len(events))
	}
	files, e := desk.List(dir, ".")
	if e != nil || len(files) != 0 {
		t.Fatal("temporary files remain")
	}
	t.Log("10 replies verified, one local self-check, no temporary files left")
}
