package probe

import (
	"errors"
	"regexp"
	"strings"
)

var relayLabel = regexp.MustCompile("^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$")
var relayTop = regexp.MustCompile("^[a-z]{2,63}$")

// One canonical origin is used for pairing, every signature and every request.
func RelayOrigin(raw string) (string, error) {
	invalid := errors.New("请填写 HTTPS 中继域名，不含账号、端口、路径或参数")
	for _, ch := range raw {
		if ch > 127 {
			return "", invalid
		}
	}
	origin := strings.TrimSuffix(strings.ToLower(strings.Trim(raw, " ")), "/")
	domain, ok := strings.CutPrefix(origin, "https://")
	labels := strings.Split(domain, ".")
	top := labels[len(labels)-1]
	if !ok || len(domain) > 253 || len(labels) < 2 || !relayTop.MatchString(top) || top == "local" || top == "localhost" || top == "internal" {
		return "", invalid
	}
	for _, part := range labels {
		if !relayLabel.MatchString(part) {
			return "", invalid
		}
	}
	return origin, nil
}
func ValidPeer(peer string) bool { return isHex(peer, 32) && peer != strings.Repeat("0", 64) }
