// Package probe is the limited v0.7 reachability protocol. This package
// cannot access local documents and does not import os/exec.
package probe

import (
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
	"mime"
	"net/http"
	"shadow.local/agent/internal/diagnostic"
	"strconv"
	"strings"
	"time"
)

const Rounds = 10

type client struct {
	origin string
	peer   string
	http   *http.Client
}
type reply struct {
	receipts                                                               bool
	V                                                                      int
	Status, Version, Peer, Region, Ticket, Device, Work, Nonce, Proof, Via string
	Expires, At                                                            int64
	Seq                                                                    *int
}

var invalid = errors.New("验证响应格式不正确")

func isHex(s string, n int) bool {
	if len(s) != 2*n || strings.ToLower(s) != s {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}
func ValidKey(s string) bool { return isHex(s, 32) }
func (c client) request(ctx context.Context, token string, fields map[string]any) (reply, error) {
	var result reply
	method := "GET"
	var body io.Reader
	if fields != nil {
		method = "POST"
		raw, err := json.Marshal(fields)
		if err != nil {
			return result, err
		}
		body = bytes.NewReader(raw)
	}
	req, e := http.NewRequestWithContext(ctx, method, c.origin+"/api/probe", body)
	if e != nil {
		return result, e
	}
	req.Header.Set("Cache-Control", "no-store")
	req.Header.Set("User-Agent", "Shadow-Agent/0.9")
	if fields != nil {
		req.Header.Set("Origin", c.origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, e := c.http.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		return result, errors.New("无法连接验证服务，请检查网络和系统时间")
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		switch resp.StatusCode {
		case 401:
			return result, errors.New("口令或签名未获服务端认可")
		case 403:
			return result, errors.New("设备验证失败，请重新开启")
		case 410:
			return result, errors.New("会话已过期或已被另一设备替换")
		default:
			return result, fmt.Errorf("服务返回 HTTP %d", resp.StatusCode)
		}
	}
	typ, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if typ != "application/json" {
		return result, invalid
	}
	raw, e := io.ReadAll(io.LimitReader(resp.Body, 2049))
	if e != nil || len(raw) > 2048 {
		return result, invalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&result) != nil || result.V != 7 || dec.Decode(new(any)) != io.EOF {
		return result, invalid
	}
	result.receipts = resp.Header.Get("X-Shadow-Checks") == "1"
	return result, nil
}
func verify(c client, ticket string, seq int, m reply, now time.Time) bool {
	if m.Seq == nil || *m.Seq != seq || seq < 0 || seq >= Rounds || m.Status != "challenge" || !isHex(m.Nonce, 16) || !isHex(m.Proof, 64) || !isHex(c.peer, 32) || !isHex(ticket, 32) {
		return false
	}
	if m.At < now.Unix()-90 || m.At > now.Unix()+90 {
		return false
	}
	pub, _ := hex.DecodeString(c.peer)
	sig, _ := hex.DecodeString(m.Proof)
	payload := strings.Join([]string{"shadow-check-work/v2", c.origin, "exchange", strconv.FormatInt(m.At, 10), ticket, strconv.Itoa(seq), m.Nonce}, "\n")
	return ed25519.Verify(pub, []byte(payload), sig)
}
func sign(key ed25519.PrivateKey, ticket string, seq int, nonce string) string {
	data, _ := hex.DecodeString(ticket + nonce)
	p := append([]byte("shadow-pages-check/v2\x00"), byte(seq))
	return hex.EncodeToString(ed25519.Sign(key, append(p, data...)))
}

type Event struct {
	Stage    string
	Count    int
	Expires  time.Time
	Detailed bool
}

func Connect(ctx context.Context, host, peer, key string, onFirst func(context.Context) (diagnostic.Receipt, error), emit func(Event)) error {
	if canonical, err := RelayOrigin(host); err != nil || canonical != host {
		return errors.New("请在设置中填写中继地址")
	}
	if !ValidPeer(peer) {
		return errors.New("旧版自检需要在设置中填写对应的验证公钥")
	}
	httpClient := &http.Client{Transport: Transport(ctx), Timeout: 24 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer httpClient.CloseIdleConnections()
	return (client{host, peer, httpClient}).session(ctx, key, onFirst, emit)
}
func (c client) session(parent context.Context, key string, onFirst func(context.Context) (diagnostic.Receipt, error), emit func(Event)) error {
	if !ValidKey(key) {
		return errors.New("口令应为 64 位小写十六进制")
	}
	config, err := c.request(parent, "", nil)
	if err != nil {
		return err
	}
	fingerprint := fmt.Sprintf("%x", sha256.Sum256([]byte(c.peer)))[:12]
	if config.Status != "configured" || config.Peer != fingerprint || config.Version != "0.7.0" {
		return errors.New("服务版本或配对公钥不匹配，未提交口令")
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	defer clear(priv)
	fields := map[string]any{"op": "open", "pub": hex.EncodeToString(pub)}
	detailed := config.receipts
	if detailed {
		fields["checks"] = 1
	}
	open, err := c.request(parent, key, fields)
	key = ""
	if err != nil {
		return err
	}
	if open.Status != "open" || !isHex(open.Ticket, 32) || !isHex(open.Device, 32) || open.Work != c.peer {
		return errors.New("会话配对验证失败")
	}
	expiry := time.UnixMilli(open.Expires)
	if time.Until(expiry) <= 0 || time.Until(expiry) > 310*time.Second {
		return errors.New("会话时间异常，请检查系统时钟")
	}
	ctx, stop := context.WithDeadline(parent, expiry)
	defer stop()
	count := 0
	defer func() {
		if count >= Rounds || time.Now().After(expiry) {
			return
		}
		end, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		_, _ = c.request(end, open.Device, map[string]any{"op": "cancel", "ticket": open.Ticket})
	}()
	emit(Event{"ready", 0, expiry, detailed})

	// Start waiting for the next round while acknowledgement of this one
	// travels back. Never act on a prefetched challenge until delivery is confirmed.
	type pending struct {
		challenge reply
		err       error
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	listen := func(seq int) <-chan pending {
		ch := make(chan pending, 1)
		go func() {
			for {
				x, e := c.request(sessionCtx, open.Device, map[string]any{"op": "listen", "ticket": open.Ticket, "seq": seq})
				if e != nil || x.Status != "waiting" {
					ch <- pending{x, e}
					return
				}
			}
		}()
		return ch
	}
	next := listen(0)
	for count < Rounds {
		var p pending
		select {
		case p = <-next:
		case <-ctx.Done():
			return ctx.Err()
		}
		if p.err != nil {
			return p.err
		}
		challenge := p.challenge
		if !verify(c, open.Ticket, count, challenge, time.Now()) {
			return errors.New("拒绝无效或过期的 Work 签名")
		}
		var receipt diagnostic.Receipt
		var checkErr error
		if count == 0 {
			receipt, checkErr = onFirst(ctx)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !detailed && checkErr != nil {
				return fmt.Errorf("联调自检失败，未签名：%w", checkErr)
			}
			if !receipt.Valid() || receipt.OK() != (checkErr == nil) {
				return errors.New("本机自检状态不完整，停止发送")
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		req := map[string]any{"op": "reply", "ticket": open.Ticket,
			"seq": count, "nonce": challenge.Nonce, "at": challenge.At, "proof": challenge.Proof,
			"signature": sign(priv, open.Ticket, count, challenge.Nonce)}
		if detailed && count == 0 {
			req["check"] = receipt
			req["checkSig"] = hex.EncodeToString(ed25519.Sign(priv, receipt.Payload(c.origin, open.Ticket, count, challenge.Nonce)))
		}
		if count+1 < Rounds && checkErr == nil {
			next = listen(count + 1)
		}
		r, e := c.request(ctx, open.Device, req)
		if e != nil {
			return e
		}
		if r.Status != "delivered" {
			return invalid
		}
		count++
		if checkErr != nil {
			emit(Event{"failed", count, expiry, detailed})
			return fmt.Errorf("已回传失败状态，详情仅在本机显示：%w", checkErr)
		}
		emit(Event{"signed", count, expiry, detailed})
	}
	return nil
}
