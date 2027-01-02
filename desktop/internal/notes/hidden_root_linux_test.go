//go:build linux

package notes

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExplicitHiddenProgramRoot(t *testing.T) {
	if os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		t.Skip("requires an ordinary Linux account")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, tc := range []struct {
		path string
		want bool
	}{
		{".config/caelestia", true},
		{".dotfiles/hypr", true},
		{"workspace/.hidden", true},
		{".config", false},
		{".local", false},
		{".local/share", false},
		{".ssh/config", false},
		{".gnupg", false},
		{".aws", false},
		{".codex/sessions", false},
		{".secrets", false},
	} {
		t.Run(tc.path, func(t *testing.T) {
			p := filepath.Join(home, tc.path)
			if err := os.MkdirAll(p, 0700); err != nil {
				t.Fatal(err)
			}
			r, err := os.OpenRoot(p)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if err := checkProgramRoot(r); (err == nil) != tc.want {
				t.Fatalf("expected allowed=%v, got %v", tc.want, err)
			}
		})
	}
}
