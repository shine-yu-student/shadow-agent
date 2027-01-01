package notes

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestInvitationFormat(t *testing.T) {
	now := time.Unix(1800000000, 0)
	host := "https://test-probe.vercel.app"
	pub := nonce(32)
	codeFor := func(until int64) string {
		b, _ := hex.DecodeString(pub)
		b = binary.BigEndian.AppendUint32(b, uint32(until))
		h := sha256.Sum256([]byte(fmt.Sprintf("shadow-pair/1\n%s\n%s\n%d", host, pub, until)))
		return "SA1-" + base64.RawURLEncoding.EncodeToString(append(b, h[:4]...))
	}
	code := codeFor(now.Unix() + 600)
	valid, e := ParseInvite(host, " "+code+"\n", now)
	if e != nil || valid.Work != pub || valid.Until != now.Unix()+600 || valid.Fingerprint() != sum(pub)[:12] {
		t.Fatal("correct invitation failed")
	}
	for _, bad := range []string{"", strings.Repeat("0", 64), code[:50], codeFor(now.Unix()), codeFor(now.Unix() + 620), code[:45] + "!" + code[46:]} {
		if _, e := ParseInvite(host, bad, now); e == nil {
			t.Fatal("malformed, expired or future code accepted")
		}
	}
	if _, e := ParseInvite(host+"x", code, now); e == nil {
		t.Fatal("wrong service")
	}
}
