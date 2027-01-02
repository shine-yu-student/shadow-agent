package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type relaySocketKey struct{}

// One connection, one in-flight device request. The receive goroutine keeps
// the socket open during idle subscriptions, so the relay can hibernate.
type relaySocket struct {
	mu         sync.Mutex
	host, peer string
	http       *http.Client
	conn       *websocket.Conn
	in         <-chan socketMessage
	stop       context.CancelFunc
	lastPong   time.Time
}
type socketMessage struct {
	ID     string          `json:"id"`
	Status int             `json:"status"`
	Body   json.RawMessage `json:"body"`
}

func (s *relaySocket) reset() {
	if s.stop != nil {
		s.stop()
		s.stop = nil
	}
	if s.conn != nil {
		_ = s.conn.CloseNow()
		s.conn = nil
	}
	s.in = nil
	s.lastPong = time.Time{}
}
func (s *relaySocket) close() { s.mu.Lock(); defer s.mu.Unlock(); s.reset() }
func (s *relaySocket) connect(ctx context.Context, token string) error {
	url := "wss://" + strings.TrimPrefix(s.host, "https://") + "/api/text/v3/ws?role=device&work=" + s.peer
	h := http.Header{"Authorization": {"Bearer " + token}, "Origin": {s.host}, "User-Agent": {"Shadow-Text/0.21"}}
	c, resp, e := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPClient: s.http, HTTPHeader: h, CompressionMode: websocket.CompressionDisabled})
	if e != nil {
		if resp != nil {
			if resp.StatusCode == 401 || resp.StatusCode == 403 || resp.StatusCode == 410 {
				return errExpired
			}
			return fmt.Errorf("WebSocket 建立失败 · HTTP %d", resp.StatusCode)
		}
		return errors.New("WebSocket 中继连接失败")
	}
	c.SetReadLimit(maxWire)
	life, stop := context.WithCancel(context.Background())
	ch := make(chan socketMessage, 8)
	s.conn, s.in, s.stop = c, ch, stop
	s.lastPong = time.Now()
	go func() {
		defer close(ch)
		for {
			kind, raw, e := c.Read(life)
			if e != nil {
				return
			}
			if kind != websocket.MessageText {
				return
			}
			var msg socketMessage
			d := json.NewDecoder(bytes.NewReader(raw))
			d.DisallowUnknownFields()
			if d.Decode(&msg) != nil || !isHex(msg.ID, 16) || len(msg.Body) > maxWire || msg.Status < 200 || msg.Status > 599 {
				return
			}
			select {
			case ch <- msg:
			case <-life.Done():
				return
			}
		}
	}()
	return nil
}
func (s *relaySocket) request(ctx context.Context, token string, payload map[string]any) (envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	listen := payload["op"] == "listen"
	if ctx.Err() != nil {
		return envelope{}, ctx.Err()
	}
	if s.conn == nil {
		if e := s.connect(ctx, token); e != nil {
			if errors.Is(e, errExpired) {
				return envelope{}, e
			}
			if payload["op"] == "reply" {
				return envelope{}, errReply
			}
			if listen {
				return envelope{}, errListen
			}
			return envelope{}, e
		}
	}
	// A local idle-listen timer can otherwise look healthy during a silent,
	// half-open connection. The read goroutine receives RFC 6455 pongs;
	// Cloudflare handles these control frames without waking an idle DO.
	// Ping does not renew authorization: only the following listen does.
	if listen && time.Since(s.lastPong) >= time.Minute {
		ping, stop := context.WithTimeout(ctx, 5*time.Second)
		e := s.conn.Ping(ping)
		stop()
		if e != nil {
			s.reset()
			return envelope{}, errListen
		}
		s.lastPong = time.Now()
	}
	id := nonce(16)
	raw, e := json.Marshal(map[string]any{"id": id, "auth": token, "body": payload})
	if e != nil || len(raw) > maxWire {
		return envelope{}, errResponse
	}
	write, stop := context.WithTimeout(ctx, 10*time.Second)
	e = s.conn.Write(write, websocket.MessageText, raw)
	stop()
	if e != nil {
		s.reset()
		if listen {
			return envelope{}, errListen
		}
		if payload["op"] == "reply" {
			return envelope{}, errReply
		}
		return envelope{}, errors.New("WebSocket 发送未确认，已停止")
	}
	dur := 30 * time.Second
	if listen {
		dur = 14 * time.Second
	}
	t := time.NewTimer(dur)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			s.reset()
			return envelope{}, ctx.Err()
		case <-t.C:
			if listen {
				return envelope{V: 12, Status: "waiting"}, nil
			}
			s.reset()
			if payload["op"] == "reply" {
				return envelope{}, errReply
			}
			return envelope{}, errors.New("WebSocket 回执超时，结果未确认")
		case m, ok := <-s.in:
			if !ok {
				s.reset()
				if listen {
					return envelope{}, errListen
				}
				if payload["op"] == "reply" {
					return envelope{}, errReply
				}
				return envelope{}, errors.New("WebSocket 已断开，结果未确认")
			}
			var r envelope
			d := json.NewDecoder(bytes.NewReader(m.Body))
			d.DisallowUnknownFields()
			if d.Decode(&r) != nil || r.V != 12 {
				s.reset()
				return envelope{}, errResponse
			}
			s.lastPong = time.Now()
			// A task for a timed-out idle subscription is still valid if its
			// signed sequence is the one currently requested. Never accept a
			// stale task under a different sequence.
			if m.ID != id {
				want, _ := payload["seq"].(int)
				if !listen || r.Status != "task" || r.Job == nil || r.Job.Seq == nil || *r.Job.Seq != want {
					continue
				}
			}
			if m.Status >= 300 {
				if m.Status == 410 {
					return envelope{}, errExpired
				}
				if m.Status == 502 || m.Status == 503 || m.Status == 504 {
					s.reset()
					if listen {
						return envelope{}, errListen
					}
					if payload["op"] == "reply" {
						return envelope{}, errReply
					}
				}
				return envelope{}, fmt.Errorf("WebSocket 中继返回 HTTP %d", m.Status)
			}
			return r, nil
		}
	}
}
