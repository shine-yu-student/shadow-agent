package notes

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"shadow.local/agent/internal/probe"
	"strings"
	"time"
)

// The code carries only a public Ed25519 key, expiry and a transcription check.
// The operator chooses the agent in the GTK window. The checksum alone does
// not authenticate the sender. Every job still needs the matching signature.
type Invite struct {
	Work, Relay string
	Until       int64
}

func (a Invite) Fingerprint() string { return sum(a.Work)[:12] }
func (a Invite) valid(now int64) bool {
	return isHex(a.Work, 32) && a.Work != strings.Repeat("0", 64) && a.Until > now && a.Until <= now+615
}
func ParseInvite(host, code string, now time.Time) (Invite, error) {
	origin, e := probe.RelayOrigin(host)
	if e != nil {
		return Invite{}, e
	}
	code = strings.TrimSpace(code)
	bad := errors.New("请粘贴当前 agent 提供的完整 SA1- 配对码")
	if len(code) != 58 || !strings.HasPrefix(code, "SA1-") {
		return Invite{}, bad
	}
	raw, e := base64.RawURLEncoding.Strict().DecodeString(code[4:])
	if e != nil || len(raw) != 40 {
		return Invite{}, bad
	}
	inv := Invite{Work: hex.EncodeToString(raw[:32]), Relay: origin, Until: int64(binary.BigEndian.Uint32(raw[32:36]))}
	check := sha256.Sum256([]byte(fmt.Sprintf("shadow-pair/1\n%s\n%s\n%d", origin, inv.Work, inv.Until)))
	if !bytes.Equal(check[:4], raw[36:]) {
		return Invite{}, errors.New("配对码校验失败，请核对服务地址和完整配对码")
	}
	if !inv.valid(now.Unix()) {
		return Invite{}, errors.New("配对码过期或时间不正确，请生成新码并核对系统时间")
	}
	return inv, nil
}
