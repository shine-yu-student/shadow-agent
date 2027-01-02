package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"os"
	"path/filepath"
	"shadow.local/agent/internal/notes"
	"strings"
	"testing"
	"time"
)

const testRelay = "https://test-probe.vercel.app"

func localHub(t *testing.T) *Hub {
	t.Helper()
	d := t.TempDir()
	for _, k := range []string{"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_RUNTIME_DIR"} {
		t.Setenv(k, filepath.Join(d, k))
	}
	p, e := locations()
	if e != nil {
		t.Fatal(e)
	}
	h, e := newHub(p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.shutdown)
	return h
}
func TestLocalSettings(t *testing.T) {
	h := localHub(t)
	c := cloneConfig(h.cfg)
	c.Preferences.Relay = testRelay
	k := strings.Repeat("a", 64)
	c.Preferences.ProxyMode = "manual"
	c.Preferences.Theme = "dark"
	c.Preferences.ReconnectSeconds = 120
	c.Preferences.Proxy = "socks5://127.0.0.1:1080"
	c.Projects[0].Agents[0].Policy.Project = true
	c.Projects[0].Agents[0].Policy.Programs = true
	c.Projects[0].Agents[0].Policy.Admin = true
	var out Settings
	if err := h.Save(Revision{Config: c, Key: k}, &out); err != nil || !out.HasKey {
		t.Fatal(err)
	}
	data, e := os.ReadFile(h.path.configFile())
	if e != nil || strings.Contains(string(data), k) {
		t.Fatal("key in settings")
	}
	for _, f := range []string{h.path.configFile(), h.path.keyFile()} {
		st, e := os.Stat(f)
		if e != nil || st.Mode().Perm() != 0600 {
			t.Fatal(e)
		}
	}
	fresh, e := newHub(h.path)
	if e != nil {
		t.Fatal(e)
	}
	cfg := fresh.cfg
	if p := cfg.Projects[0].Agents[0].Policy; !p.Project || !p.Programs || !p.Admin || cfg.Preferences != c.Preferences {
		t.Fatal("configuration lost")
	}
	if k2, e := h.path.loadKey(testRelay); e != nil || k2 != k {
		t.Fatal("not restored")
	}
	if !h.path.private(filepath.Dir(h.path.Data)) || !h.path.private(h.path.Config) {
		t.Fatal("private path check")
	}
	for _, u := range []string{"https://user:pw@a:42", "http://localhost:0", "https://example.org:8888?q=1", "not a url", "https://example.org:8080/path"} {
		c.Preferences.Proxy = u
		if err := h.Save(Revision{Config: c}, &out); err == nil {
			t.Fatal("proxy accepted")
		}
	}
	cfg.Preferences.Proxy = ""
	cfg.Preferences.ProxyMode = "direct"
	if err := h.Save(Revision{Config: cfg, Forget: true}, &out); err != nil || out.HasKey {
		t.Fatal("forget")
	}
	if _, e := os.Stat(h.path.keyFile()); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("key not removed")
	}
	if err := os.Symlink(h.path.configFile(), h.path.keyFile()); err != nil {
		t.Fatal(err)
	}
	if _, e := h.path.loadKey(testRelay); e == nil {
		t.Fatal("symlink accepted")
	}
}
func testCode() string {
	var b [40]byte
	rand.Read(b[:32])
	until := time.Now().Unix() + 500
	binary.BigEndian.PutUint32(b[32:], uint32(until))
	check := sha256.Sum256([]byte(fmt.Sprintf("shadow-pair/1\n%s\n%x\n%d", testRelay, b[:32], until)))
	copy(b[36:], check[:4])
	return "SA1-" + base64.RawURLEncoding.EncodeToString(b[:])
}
func testWindow(t *testing.T, h *Hub) *rpc.Client {
	s := rpc.NewServer()
	if e := s.RegisterName("Hub", h); e != nil {
		t.Fatal(e)
	}
	a, b := net.Pipe()
	go s.ServeConn(a)
	c := rpc.NewClient(b)
	t.Cleanup(func() { c.Close() })
	return c
}
func waitState(t *testing.T, c *rpc.Client, id, status string) View {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		var v View
		if e := c.Call("Hub.View", id, &v); e != nil {
			t.Fatal(e)
		}
		if v.States[id].Status == status {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatal("timeout", v.States[id].Status, v.States[id].Failure)
		}
		time.Sleep(time.Millisecond * 10)
	}
}
func TestParallelAgentsAndWindowLifetime(t *testing.T) {
	h := localHub(t)
	dir := t.TempDir()
	other := t.TempDir()
	c := cloneConfig(h.cfg)
	c.Preferences.Relay = testRelay
	p := &c.Projects[0]
	p.Folders = []FolderSpec{{Path: dir}, {Path: other}}
	p.Agents[0].Policy.Project = true
	p.Agents = append(p.Agents, newAgent("只读素材"))
	p.Agents[1].Policy.Media = true
	p.Agents[1].Policy.Folders[other] = Access{Exclude: true}
	a, b := p.Agents[0].ID, p.Agents[1].ID
	secret := strings.Repeat("c", 64)
	code1, code2 := testCode(), testCode()
	one, e := notes.ParseInvite(testRelay, code1, time.Now())
	if e != nil {
		t.Fatal(e)
	}
	h.runner = func(ctx context.Context, k string, inv notes.Invite, root *os.Root, snap *notes.Snapshot, emit func(notes.Event), media ...*notes.Media) error {
		if k != secret || root.Name() != dir || (snap != nil) != (inv == one) {
			return errors.New("wrong key, root or permission")
		}
		emit(notes.Event{Stage: "ready", Folder: "."})
		emit(notes.Event{Stage: "local", Message: inv.Fingerprint()})
		<-ctx.Done()
		return ctx.Err()
	}
	ui := testWindow(t, h)
	if e := ui.Call("Hub.Save", Revision{Config: c}, &Settings{}); e != nil {
		t.Fatal(e)
	}
	if e := ui.Call("Hub.Start", StartRequest{ID: a, Code: code1, Key: secret}, &State{}); e != nil {
		t.Fatal(e)
	}
	waitState(t, ui, a, "已连接")
	if e := ui.Call("Hub.Start", StartRequest{ID: b, Code: code1}, &State{}); e == nil {
		t.Fatal("code reused")
	}
	if e := ui.Call("Hub.Start", StartRequest{ID: b, Code: code2}, &State{}); e != nil {
		t.Fatal(e)
	}
	waitState(t, ui, b, "已连接")
	ui.Close()
	ui = testWindow(t, h)
	var settings Settings
	if e := ui.Call("Hub.Load", 0, &settings); e != nil || !settings.HasKey {
		t.Fatal(e)
	}
	reopened := waitState(t, ui, b, "已连接")
	if !reopened.States[a].Live || reopened.States[a].Fingerprint == reopened.States[b].Fingerprint || reopened.States[a].Log != "" || strings.Contains(reopened.States[b].Log, one.Fingerprint()) {
		t.Fatal("agent state mixed")
	}
	settings.Config.Active = b
	if e := ui.Call("Hub.Save", Revision{Config: settings.Config}, &Settings{}); e != nil {
		t.Fatal(e)
	}
	// Adding a project directory must not disclose it to another active Agent.
	added := FolderSpec{Path: t.TempDir()}
	settings.Config.Projects[0].updateFolders(append(settings.Config.Projects[0].Folders, added))
	var adjusted Settings
	if e := ui.Call("Hub.Save", Revision{Config: settings.Config}, &adjusted); e != nil {
		t.Fatal("hot add to project", e)
	}
	for _, peer := range adjusted.Config.Projects[0].Agents {
		if !peer.Policy.Folders[added.Path].Exclude {
			t.Fatal("new folder implicitly granted")
		}
	}
	if v := waitState(t, ui, b, "已连接"); !v.States[a].Live {
		t.Fatal("other session disconnected")
	}
	settings = adjusted
	settings.Config.Projects[0].Agents[1].Policy.Programs = true
	settings.Config.Projects[0].Agents[1].Policy.Project = true
	if e := ui.Call("Hub.Save", Revision{Config: settings.Config}, &Settings{}); e == nil {
		t.Fatal("active grant changed")
	}
	if e := ui.Call("Hub.Stop", a, new(int)); e != nil {
		t.Fatal(e)
	}
	if !waitState(t, ui, a, "已断开").States[b].Live {
		t.Fatal("unrelated agent stopped")
	}
	h.shutdown()
	if waitState(t, ui, b, "已断开").States[b].Live {
		t.Fatal("quit did not drain workers")
	}
	raw, _ := os.ReadFile(h.path.configFile())
	if strings.Contains(string(raw), code1) || strings.Contains(string(raw), code2) {
		t.Fatal("pairing code persisted")
	}
}

func TestReconnectSettingBounds(t *testing.T) {
	c := initial()
	if c.Preferences.retrySeconds() != 60 {
		t.Fatal("wrong default")
	}
	for _, tc := range []struct {
		value int
		valid bool
	}{{0, true}, {5, true}, {60, true}, {300, true}, {4, false}, {301, false}, {-1, false}} {
		c.Preferences.ReconnectSeconds = tc.value
		if err := c.validate(); (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
	}
}

func TestCheckoutDefaults(t *testing.T) {
	h := localHub(t)
	root := t.TempDir()
	exe := filepath.Join(root, "desktop", "dist", "shadow-agent")
	if len(firstConfig(exe, h.path).Projects[0].Folders) != 0 {
		t.Fatal("unknown checkout selected")
	}
	for _, f := range []string{"desktop/go.mod", "build.sh", "server/vercel.json"} {
		file := filepath.Join(root, f)
		if e := os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(file, []byte("test"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	cfg := firstConfig(exe, h.path)
	p, a := cfg.find(cfg.Active)
	if e := cfg.validate(); e != nil || len(p.Folders) != 1 || p.Folders[0].Path != root || a.Policy.Project || a.Policy.Media || a.Policy.Programs {
		t.Fatal("invalid initial project", e)
	}
}

func TestFolderIsolation(t *testing.T) {
	root, extra, newDir := FolderSpec{Path: t.TempDir()}, FolderSpec{Path: t.TempDir()}, FolderSpec{Path: t.TempDir()}
	p := Project{Folders: []FolderSpec{root, extra}, Agents: []Agent{newAgent("A"), newAgent("B")}}
	p.Agents[1].Policy = Permissions{Project: true, Programs: true, Media: true, Folders: map[string]Access{extra.Path: {Exclude: true}}}
	p.updateFolders([]FolderSpec{root, extra, newDir})
	rights := p.Agents[1].Policy
	if !rights.Programs || !rights.Folders[extra.Path].Exclude || !rights.Folders[newDir.Path].Exclude {
		t.Fatal("changed permissions or disclosed extra root")
	}
	p.updateFolders([]FolderSpec{extra, root, newDir})
	rights = p.Agents[1].Policy
	if rights.Project || rights.Programs || rights.Media || len(rights.Folders) != 0 {
		t.Fatal("new primary inherited another agent's permissions")
	}
}

func TestRelaySwitchDuringHandshake(t *testing.T) {
	h := localHub(t)
	old, newHost := testRelay, "https://relay.example.org"
	keyA, keyB := strings.Repeat("b", 64), strings.Repeat("c", 64)
	c := cloneConfig(h.cfg)
	c.Projects[0].Folders = []FolderSpec{{Path: t.TempDir()}}
	id := c.Projects[0].Agents[0].ID
	var s Settings
	if h.Save(Revision{Config: c, Key: keyA}, &s) == nil {
		t.Fatal("unbound key accepted")
	}
	c.Preferences.Relay = old
	if err := h.Save(Revision{Config: c}, &s); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(h.path.keyFile(), []byte(keyA+"\n")); err != nil {
		t.Fatal(err)
	}
	if err := h.Load(0, &s); err != nil || s.HasKey || s.Warning == "" {
		t.Fatal("unbound key reused or warning missing")
	}
	if err := h.Start(StartRequest{ID: id, Code: testCode()}, &State{}); err == nil {
		t.Fatal("old key used for a new relay")
	}
	if err := h.Save(Revision{Config: c, Key: keyA}, &s); err != nil || !s.HasKey {
		t.Fatal(err)
	}
	if k, err := h.path.loadKey(newHost); err != nil || k != "" {
		t.Fatal("key crossed origins")
	}
	wait := make(chan struct{})
	h.runner = func(ctx context.Context, key string, inv notes.Invite, _ *os.Root, _ *notes.Snapshot, emit func(notes.Event), _ ...*notes.Media) error {
		if inv.Relay != old || key != keyA {
			return errors.New("wrong handshake")
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
		emit(notes.Event{Stage: "ready"})
		<-ctx.Done()
		return ctx.Err()
	}
	if err := h.Start(StartRequest{ID: id, Code: testCode(), Key: keyA}, &State{}); err != nil {
		t.Fatal(err)
	}
	c.Preferences.Relay = newHost
	if err := h.Save(Revision{Config: c}, &s); err != nil || s.HasKey {
		t.Fatal("previous key advertised after switch")
	}
	if err := h.Save(Revision{Config: c, Key: keyB}, &s); err != nil || !s.HasKey {
		t.Fatal(err)
	}
	close(wait)
	v := waitState(t, testWindow(t, h), id, "已连接")
	if v.States[id].Relay != old {
		t.Fatal("live connection changed relay")
	}
	if key, err := h.path.loadKey(newHost); err != nil || key != keyB {
		t.Fatal("late handshake clobbered new key")
	}
	if _, err := notes.ParseInvite(newHost, testCode(), time.Now()); err == nil {
		t.Fatal("invite accepted for another origin")
	}
}

func TestHotPrimaryPreservesOtherAgentRestrictions(t *testing.T) {
	a, b, c := FolderSpec{Path: t.TempDir()}, FolderSpec{Path: t.TempDir()}, FolderSpec{Path: t.TempDir()}
	p := Project{Folders: []FolderSpec{a, b}, Agents: []Agent{newAgent("A"), newAgent("B")}}
	p.Agents[0].Policy = Permissions{Project: true, Programs: true, Folders: map[string]Access{}}
	p.Agents[1].Policy = Permissions{Project: true, Folders: map[string]Access{b.Path: {Exclude: true}}}
	p.updateFoldersHot([]FolderSpec{b, c, a})
	v := p.Agents[1].Policy
	if !v.Project || !v.Folders[b.Path].Exclude || !v.Folders[c.Path].Exclude {
		t.Fatal("promoting directory silently expanded other Agent access")
	}
	g := grants(&p, v)
	if len(g) != 1 || g[0].Path != a.Path {
		t.Fatal("wrong preserved grants", g)
	}
	p.updateFoldersHot(nil)
	if len(grants(&p, p.Agents[0].Policy)) != 0 || !p.Agents[0].Policy.Programs {
		t.Fatal("revocation or session policy lost")
	}
}

func TestRetryOnlyRequestedSession(t *testing.T) {
	h := localHub(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := &session{state: State{Live: true, Ready: true, Status: "已连接"}, cancel: cancel}
	h.sessions["demo"] = s
	ui := testWindow(t, h)
	for _, stop := range []bool{false, true} {
		done := make(chan bool, 1)
		go func() { done <- h.waitRetry(ctx, s, "relay down") }()
		if !waitState(t, ui, "demo", "等待重连").States["demo"].CanRetry {
			t.Fatal("retry hidden")
		}
		if h.Retry("other", new(int)) == nil {
			t.Fatal("cross-session retry")
		}
		if stop {
			h.Stop("demo", new(int))
		} else if err := ui.Call("Hub.Retry", "demo", new(int)); err != nil {
			t.Fatal(err)
		}
		select {
		case ok := <-done:
			if ok == stop {
				t.Fatal("incorrect outcome")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("retry wait stuck")
		}
		if h.Retry("demo", new(int)) == nil {
			t.Fatal("retry replay")
		}
	}
}
