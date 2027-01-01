package probe

import "testing"

func TestRelayOrigin(t *testing.T) {
	const origin = "https://relay.example.org"
	if got, err := RelayOrigin(" HTTPS://Relay.Example.org/ "); err != nil || got != origin {
		t.Fatalf("normalization failed (%q)", got)
	}
	for _, raw := range []string{"", "http://example.org", origin + "?x", origin + "#", origin + "//", origin + "/api", origin + ":443", origin + "\n", "https://user@example.org", "https://127.0.0.1", "https://[::1]", "https://x.local", "https://x.internal", "https://-a.example.org", "https://a..example.org", "https://bücher.example.org"} {
		if _, err := RelayOrigin(raw); err == nil {
			t.Fatalf("unexpectedly accepted %q", raw)
		}
	}
}
