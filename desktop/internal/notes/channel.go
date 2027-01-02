package notes

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"shadow.local/agent/internal/probe"
)

const maxWire = 8 * Frame
const domain = "shadow-text/3/"

type job struct {
	Op, Ticket, Nonce, Proof string
	Seq                      *int
	At                       int64
	Action                   Action
}
type envelope struct {
	V, Pairing                         int
	Live, WS                           bool
	Status, Peer, Ticket, Device, Work string
	Expires                            int64
	Job                                *job
}
type channel struct {
	host, peer string
	http       *http.Client
}
type Event struct {
	Stage   string
	Folder  string
	Count   int
	Message string
	Expires time.Time
}

var errListen = errors.New("等待任务时与中继失去连接")
var errReply = errors.New("与中继失去连接，回执未确认")
var errExpired = errors.New("会话已到期，请重新配对")

type retryKey struct{}
type RetryPrompt func(context.Context, string) bool

func WithRetry(ctx context.Context, prompt RetryPrompt) context.Context {
	return context.WithValue(ctx, retryKey{}, prompt)
}
func awaitRetry(ctx context.Context, reason error, until time.Time) error {
	fn, _ := ctx.Value(retryKey{}).(RetryPrompt)
	if fn == nil {
		return reason
	}
	wait, cancel := context.WithDeadline(ctx, until)
	defer cancel()
	if wait.Err() == nil && fn(wait, reason.Error()) && wait.Err() == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if wait.Err() != nil {
		return errExpired
	}
	return reason
}

// The ordinary idle-listen loop may reconnect using the same already-approved
// device grant. A fixed outage deadline bounds background retries; it is reset
// only after a healthy listen. A user can still use the manual Retry button.
// Receipt retries after a possibly performed action retain the separate
// manual-only awaitRetry path and their original signature deadline.
const idleRetryInterval = 60 * time.Second

type retryDelayKey struct{}

// The device's local configuration is evaluated at each new waiting period.
func WithIdleRetryDelay(ctx context.Context, delay func() time.Duration) context.Context {
	return context.WithValue(ctx, retryDelayKey{}, delay)
}
func idleRetryDelay(ctx context.Context) time.Duration {
	fn, _ := ctx.Value(retryDelayKey{}).(func() time.Duration)
	if fn != nil {
		d := fn()
		if d >= 5*time.Second && d <= 300*time.Second {
			return d
		}
	}
	return idleRetryInterval
}

// Only a positive, bounded lease acknowledgement from the original relay
// changes the local recovery deadline. Older relays omit this field.
func renewedExpiry(now time.Time, ms int64) time.Time {
	t := time.UnixMilli(ms)
	if ms <= 0 || !t.After(now) || t.After(now.Add(24*time.Hour+10*time.Second)) {
		return time.Time{}
	}
	return t
}
func reconnectDeadline(now, confirmed time.Time, fallback time.Duration) time.Time {
	if confirmed.After(now) {
		return confirmed
	}
	return now.Add(fallback)
}

type idleRetryKey struct{}

// IdleRetryDeadline distinguishes harmless idle resubscriptions from a pending
// receipt. The callback context's earlier deadline is only the next auto-retry
// tick, not expiration of the grant.
func IdleRetryDeadline(ctx context.Context) (time.Time, bool) {
	until, ok := ctx.Value(idleRetryKey{}).(time.Time)
	return until, ok
}

func awaitIdleRetry(ctx context.Context, reason error, until time.Time, interval time.Duration) error {
	if !errors.Is(reason, errListen) {
		return reason
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !time.Now().Before(until) {
		return errExpired
	}
	wake := time.Now().Add(interval)
	if !wake.Before(until) {
		// When a configured interval is longer than the remaining grant,
		// make one final attempt before expiration rather than waiting it out.
		wake = until
		if last := until.Add(-5 * time.Second); last.After(time.Now()) {
			wake = last
		}
	}
	wait, cancel := context.WithDeadline(ctx, wake)
	defer cancel()
	wait = context.WithValue(wait, idleRetryKey{}, until)
	fn, _ := ctx.Value(retryKey{}).(RetryPrompt)
	if fn == nil {
		<-wait.Done()
	} else if wait.Err() == nil && fn(wait, reason.Error()) && wait.Err() == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !time.Now().Before(until) {
		return errExpired
	}
	if wait.Err() == context.DeadlineExceeded {
		return nil // the next idle retry tick; does NOT renew or reopen authorization
	}
	return reason // explicit refusal by the callback
}

var errResponse = errors.New("服务响应格式不正确")

func (c channel) request(ctx context.Context, secret string, payload map[string]any) (envelope, error) {
	if socket, _ := ctx.Value(relaySocketKey{}).(*relaySocket); socket != nil && payload != nil {
		return socket.request(ctx, secret, payload)
	}
	var r envelope
	method := "GET"
	var body io.Reader
	if payload != nil {
		payload["work"] = c.peer
		raw, err := json.Marshal(payload)
		if err != nil || len(raw) > maxWire {
			return r, errResponse
		}
		body = bytes.NewReader(raw)
		method = "POST"
	}
	req, e := http.NewRequestWithContext(ctx, method, c.host+"/api/text/v3", body)
	if e != nil {
		return r, errResponse
	}
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("User-Agent", "Shadow-Text/0.19")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("Origin", c.host)
	}
	resp, e := c.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if payload["op"] == "listen" {
			return r, errListen
		}
		if payload["op"] == "reply" {
			return r, errReply
		}
		return r, errors.New("工具服务连接中断，已停止本机会话")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 502 || resp.StatusCode == 503 || resp.StatusCode == 504 {
		if payload["op"] == "listen" {
			return r, errListen
		}
		if payload["op"] == "reply" {
			return r, errReply
		}
	}
	switch resp.StatusCode {
	case 401:
		return r, errors.New("口令或签名验证失败")
	case 403:
		return r, errors.New("设备身份未通过验证")
	case 404:
		return r, errors.New("服务端尚未升级至 0.12，请先更新 Vercel 项目")
	case 409:
		return r, errors.New("配对码已使用，请为当前 agent 创建新码")
	case 410:
		return r, errors.New("配对码或会话已到期，请重新配对")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return r, fmt.Errorf("工具服务返回 HTTP %d", resp.StatusCode)
	}
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if typ != "application/json" {
		return r, errResponse
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, maxWire+1))
	if e != nil && payload["op"] == "listen" {
		return r, errListen
	}
	if e != nil && payload["op"] == "reply" {
		return r, errReply
	}
	if e != nil || len(raw) > maxWire {
		return r, errResponse
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || r.V != 12 || dec.Decode(new(any)) != io.EOF {
		return r, errResponse
	}
	return r, nil
}
func callBytes(host string, j *job) []byte {
	a := j.Action
	return []byte(strings.Join([]string{domain + "call", host, j.Ticket, strconv.Itoa(*j.Seq), strconv.FormatInt(j.At, 10), j.Nonce,
		a.Tool, a.File, a.Preset, a.Base, strconv.FormatInt(a.Offset, 10), strconv.FormatBool(a.More), sum(a.Text)}, "\n"))
}
func answerBytes(host string, j *job, r Outcome) []byte {
	return []byte(strings.Join([]string{domain + "answer", host, j.Ticket, strconv.Itoa(*j.Seq), j.Nonce, j.Proof,
		r.Code, r.Rev, strconv.Itoa(r.Exit), strconv.Itoa(r.MS), strconv.FormatBool(r.More), sum(r.Output)}, "\n"))
}
func (c channel) accept(ticket string, seq int, j *job, now int64) bool {
	if j == nil || j.Op != "call" || j.Ticket != ticket || !isHex(ticket, 32) || j.Seq == nil || *j.Seq != seq ||
		seq < 0 || !isHex(j.Nonce, 16) || !isHex(j.Proof, 64) || !isHex(c.peer, 32) ||
		j.At < now-75 || j.At > now+75 || !j.Action.Valid() {
		return false
	}
	key, _ := hex.DecodeString(c.peer)
	signature, _ := hex.DecodeString(j.Proof)
	return ed25519.Verify(key, callBytes(c.host, j), signature)
}
func Start(ctx context.Context, secret string, invite Invite, parent *os.Root, input *Snapshot, emit func(Event), media ...*Media) error {
	pool := &http.Client{Transport: probe.Transport(ctx), Timeout: 21 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer pool.CloseIdleConnections()
	host, e := probe.RelayOrigin(invite.Relay)
	if e != nil {
		return e
	}
	c := channel{host, invite.Work, pool}
	return c.session(ctx, secret, invite.Until, parent, input, emit, media...)
}

func (c channel) session(parent context.Context, secret string, until int64, root *os.Root, input *Snapshot, emit func(Event), media ...*Media) error {
	if !probe.ValidKey(secret) {
		return errors.New("请输入 64 位小写十六进制的 PROBE_KEY")
	}
	if !(Invite{Work: c.peer, Until: until}).valid(time.Now().Unix()) {
		return errors.New("此配对码无效或已失效")
	}
	extras, _ := parent.Value(extraKey{}).([]Folder)
	if e := ValidateFolders(append([]Folder{{Root: root}}, extras...)); e != nil {
		return e
	}
	share, _ := parent.Value(mediaFolderKey{}).(bool)
	for _, f := range append([]Folder{{Root: root}}, extras...) {
		if f.External {
			if externalEnabled(parent) {
				if e := CheckExternal(f.Root); e != nil {
					return e
				}
			}
			continue
		}
		if live, _ := parent.Value(processKey{}).(bool); live && input != nil && input.project && !f.MediaOnly {
			if err := checkProgramRoot(f.Root); err != nil {
				return err
			}
		}
		if share || receives(parent, f.Root) || input != nil && input.project && !f.MediaOnly {
			if err := checkRoot(f.Root); err != nil {
				return err
			}
		}
	}
	cfg, e := c.request(parent, "", nil)
	if e != nil {
		return e
	}
	if cfg.Status != "ready" || cfg.Pairing != 1 || !cfg.Live {
		return errors.New("请先升级中继至 0.19.0，未发送口令")
	}
	var socket *relaySocket
	if cfg.WS {
		socket = &relaySocket{host: c.host, peer: c.peer, http: c.http}
		parent = context.WithValue(parent, relaySocketKey{}, socket)
		defer socket.close()
	}
	pub, key, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return e
	}
	defer clear(key)
	first, e := c.request(parent, secret, map[string]any{"op": "open", "pub": hex.EncodeToString(pub), "until": until, "live": true})
	secret = ""
	if e != nil {
		return e
	}
	if !first.Live || first.Status != "open" || first.Work != c.peer || !isHex(first.Ticket, 32) || !isHex(first.Device, 32) {
		return errResponse
	}
	expires := time.UnixMilli(first.Expires)
	if expires.After(time.Now().Add(910*time.Second)) || time.Until(expires) <= 0 {
		return errors.New("系统时间不匹配或会话过期")
	}
	count := 0
	defer func() {
		base := context.Background()
		if socket != nil {
			base = context.WithValue(base, relaySocketKey{}, socket)
		}
		end, stop := context.WithTimeout(base, 1500*time.Millisecond)
		defer stop()
		_, _ = c.request(end, first.Device, map[string]any{"op": "cancel", "ticket": first.Ticket})
	}()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	w, e := openSet(ctx, root, input, media)
	if e != nil {
		return e
	}
	defer w.Close()
	live, _ := parent.Value(liveFoldersKey{}).(*LiveFolders)
	if live != nil {
		live.bind(ctx, w, input)
		defer live.unbind()
	}
	w.logBatch = func(message string) { emit(Event{Stage: "batch", Message: message}) }
	emit(Event{Stage: "ready", Folder: w.roots[0].w.Name, Expires: time.Time{}})
	type pending struct {
		msg envelope
		err error
	}
	// Older Vercel relays have a five-minute rolling lease. The Cloudflare
	// relay can renew it within its configured bound; older relays do not
	// report renewal deadlines. A definite 401/403/410 still wins.
	reconnectGrace := 5 * time.Minute
	if socket != nil {
		reconnectGrace = 30 * time.Minute
	}
	var confirmedExpiry time.Time
	listen := func(seq int) <-chan pending {
		next := make(chan pending, 1)
		go func() {
			failures := 0
			reconnecting := false
			var retryUntil time.Time
			for {
				if !retryUntil.IsZero() && !time.Now().Before(retryUntil) {
					next <- pending{err: errExpired}
					return
				}
				m, e := c.request(ctx, first.Device, map[string]any{"op": "listen", "ticket": first.Ticket, "seq": seq})
				if e == nil {
					if socket != nil {
						if expiry := renewedExpiry(time.Now(), m.Expires); !expiry.IsZero() {
							confirmedExpiry = expiry
						}
					}
					if reconnecting {
						emit(Event{Stage: "resumed"})
						reconnecting = false
					}
					failures = 0
					retryUntil = time.Time{}
					if m.Status == "waiting" {
						continue
					}
					next <- pending{m, e}
					return
				}
				if !errors.Is(e, errListen) {
					next <- pending{m, e}
					return
				}
				if retryUntil.IsZero() {
					retryUntil = reconnectDeadline(time.Now(), confirmedExpiry, reconnectGrace)
				}
				if !time.Now().Before(retryUntil) {
					next <- pending{err: errExpired}
					return
				}
				// Retry only an unanswered read-only idle listen; no task or
				// receipt is issued here. Do not turn 401/403/410 into retries.
				if failures < 3 {
					failures++
					select {
					case <-ctx.Done():
						return
					case <-time.After(time.Duration(failures) * time.Second):
						continue
					}
				}
				if e = awaitIdleRetry(ctx, e, retryUntil, idleRetryDelay(ctx)); e != nil {
					next <- pending{err: e}
					return
				}
				// After a manual or timed retry, wait the configured interval between further
				// unsuccessful attempts instead of repeatedly hammering the relay.
				reconnecting = true
			}
		}()
		return next
	}
	next := listen(0)
	completed := 0
	for {
		var p pending
		select {
		case p = <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
		if p.err != nil {
			return p.err
		}
		j := p.msg.Job
		if p.msg.Status != "task" || !c.accept(first.Ticket, count, j, time.Now().Unix()) {
			return errors.New("请求签名、顺序或参数无效，已断开")
		}
		if ctx.Err() != nil {
			return context.DeadlineExceeded
		}
		var result Outcome
		release := func() {}
		if live != nil {
			result, release = live.perform(ctx, j.Action)
		} else {
			result = w.Perform(ctx, j.Action)
		}
		// Never emit shared file contents, stdout or local paths in the activity log.
		n := j.Action.Offset + int64(len(j.Action.Text)+len(result.Output))
		if j.Action.Tool == "put" {
			n = j.Action.Offset + int64(len(strings.TrimRight(j.Action.Text, "="))*6/8)
		}
		if j.Action.Tool == "media" {
			n = int64(len(strings.TrimRight(result.Output, "=")) * 6 / 8)
			if j.Action.Preset == "raw" {
				n += j.Action.Offset
			}
		}
		if !result.More {
			completed++
			status := result.Code
			if j.Action.Tool == "process" && result.Code == "ok" {
				var summary struct {
					State string `json:"state"`
					Exit  int    `json:"exit"`
				}
				if json.Unmarshal([]byte(result.Output), &summary) == nil {
					switch summary.State {
					case "running":
						status = "运行中"
					case "passed":
						status = "已完成 · 退出码 0"
					case "failed":
						status = fmt.Sprintf("运行失败 · 退出码 %d", summary.Exit)
					case "stopped":
						status = "已停止"
					}
				}
			}
			emit(Event{Stage: "local", Count: completed, Message: fmt.Sprintf("%s   ·   %s   ·   %d B", j.Action.Label(), status, n)})
		} else {
			emit(Event{Stage: "partial", Count: completed, Message: fmt.Sprintf("%s   ·   已处理 %d 字节", j.Action.Label(), n)})
		}
		if ctx.Err() != nil {
			release()
			return ctx.Err()
		}
		sig := hex.EncodeToString(ed25519.Sign(key, answerBytes(c.host, j, result)))
		body := map[string]any{"op": "reply", "ticket": first.Ticket, "seq": count, "nonce": j.Nonce,
			"proof": j.Proof, "result": result, "signature": sig}
		var generation uint64
		if live != nil {
			generation = live.generation
		}
		delivered, e := c.request(ctx, first.Device, body)
		release()
		// Only the identical signed receipt is eligible for retransmission.
		// Never call Perform again, or hold a grant lock while waiting for the user.
		retryUntil := time.Unix(j.At+75, 0)
		for errors.Is(e, errReply) && ctx.Err() == nil {
			if e = awaitRetry(ctx, e, retryUntil); e != nil {
				break
			}
			if live != nil {
				live.mu.Lock()
				if live.generation != generation {
					live.mu.Unlock()
					return errors.New("权限已变化，未重发旧回执。请核对本机结果并重新配对")
				}
			}
			delivered, e = c.request(ctx, first.Device, body)
			if live != nil {
				live.mu.Unlock()
			}
			if e == nil && delivered.Status == "delivered" {
				emit(Event{Stage: "resumed"})
			}
		}
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("第 %d 个数据块已处理，回执未确认。请核对会话目录。%w", count+1, e)
		}
		if delivered.Status != "delivered" {
			return errResponse
		}
		count++
		next = listen(count)
		if !result.More {
			emit(Event{Stage: "sent", Count: completed})
		}
	}
}
