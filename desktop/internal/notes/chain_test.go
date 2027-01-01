package notes

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// This transport exists only in the test binary. There is no public endpoint
// selector in the application or in the desktop configuration.
type loopback struct{ local *url.URL }

func (l loopback) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != "https://test-probe.vercel.app/api/text/v3" {
		return nil, fmt.Errorf("unexpected test destination")
	}
	copy := req.Clone(req.Context())
	copy.URL.Scheme = "http"
	copy.URL.Host = l.local.Host
	copy.Host = l.local.Host
	return (&http.Transport{DisableKeepAlives: true}).RoundTrip(copy)
}

func TestTextChain(t *testing.T) {
	endpoint := os.Getenv("SHADOW_CHAIN_LOOPBACK")
	if endpoint == "" {
		t.Skip("started only by tests/test_chain.py")
	}
	local, err := url.Parse(endpoint)
	if err != nil || local.Scheme != "http" || local.Hostname() != "127.0.0.1" || local.Port() == "" || local.User != nil || local.Path != "" {
		t.Fatal("only loopback is supported")
	}
	client := &http.Client{Transport: loopback{local}, Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	host := "https://test-probe.vercel.app"
	invite, err := ParseInvite(host, os.Getenv("TEST_PUBLIC_CODE"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := channel{host, invite.Work, client}
	parent, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	snapshot := "两行\nabc\n"
	ctx, cancel := context.WithTimeout(t.Context(), 180*time.Second)
	defer cancel()
	count := 0
	input := FromText(snapshot)
	project := os.Getenv("SHADOW_PROJECT_TEST") == "1"
	if project {
		input = Project(true)
		if e := parent.WriteFile("add.py", []byte("def add(a,b): return 0\n"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	var samples []*Media
	if dir := os.Getenv("SHADOW_FIXTURES"); project && dir != "" {
		ctx = WithMediaFolder(ctx)
		if e := parent.Mkdir("样片 🎞", 0700); e != nil {
			t.Fatal(e)
		}
		for _, n := range []string{"photo.png", "sound.wav", "video.mp4"} {
			b, e := os.ReadFile(dir + "/" + n)
			if e != nil || parent.WriteFile("样片 🎞/"+n, b, 0600) != nil {
				t.Fatal(n, e)
			}
		}
		for i := 0; i < 1100; i++ {
			name := fmt.Sprintf("样片 🎞/zz-分页-%04d.png", i)
			if e := parent.WriteFile(name, []byte("\x89PNG\r\n\x1a\nfixture"), 0600); e != nil {
				t.Fatal(e)
			}
		}
		{
			m, e := OpenMedia(ctx, dir+"/photo.png", 1)
			if e != nil {
				t.Fatal(e)
			}
			defer m.Close()
			samples = append(samples, m)
		}
	}
	if project && os.Getenv("SHADOW_MULTI_TEST") == "1" {
		other, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if e := other.WriteFile("add.py", []byte("other"), 0600); e != nil {
			t.Fatal(e)
		}
		logs, err := os.OpenRoot(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer logs.Close()
		if e := logs.WriteFile("sample.log", []byte("local fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		ctx = WithProjectPrograms(ctx)
		ctx = WithExternal(WithReceivers(WithFolders(ctx, []Folder{{Root: other}, {Root: logs, External: true}}), other))
		ctx = WithProposals(ctx, func(_ context.Context, _ string, p Proposal) bool { return p.Line == "/usr/bin/uname '-r'" })
		ctx = context.WithValue(ctx, adminKey{}, adminGrant{
			check:  func(AdminAction) string { return "" },
			review: func(_ context.Context, _ string, op AdminAction) bool { return op.ID == "verify-admin" },
			run:    func(context.Context, AdminAction) adminResult { return adminResult{State: "completed"} },
		})
	}
	versions := 0
	err = c.session(ctx, os.Getenv("TEST_PROBE_KEY"), invite.Until, parent, input, func(ev Event) {
		switch ev.Stage {
		case "ready":
			fmt.Println("LOOPBACK_READY")
		case "local":
			if strings.Contains(ev.Message, "运行 version ") {
				versions++
			}
		case "sent":
			count = ev.Count
			if (!project && count == 14) || (project && versions == 2) {
				cancel()
			}
		}
	}, samples...)
	if err != context.Canceled || (!project && count != 14) || (project && versions != 2) {
		t.Fatalf("count %d, error %v", count, err)
	}
}
