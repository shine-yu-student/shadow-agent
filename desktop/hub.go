package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"shadow.local/agent/internal/desk"
	"shadow.local/agent/internal/diagnostic"
	"shadow.local/agent/internal/notes"
	"shadow.local/agent/internal/probe"
	"sort"
	"strings"
	"sync"
	"time"
)

// Only the desktop user's local IPC endpoint exports these methods. Keys,
// codes, device tickets and requests are deliberately absent from Config.
type Selection struct{ Path, Digest string }
type StartRequest struct {
	ID, Code, Key string
	Document      Selection
	Media         []Selection
	Diagnostic    bool
}
type Decision struct {
	ID, Request string
	Accept      bool
}
type Review struct {
	Request, Title, Impact, Body string
	Draft                        *notes.Proposal
}
type Revision struct {
	Config Config
	Key    string
	Forget bool
}
type State struct {
	Live, Diagnostic, Ready, CanRetry                bool
	Fingerprint, Status, Folder, Log, Failure, Relay string
	Count                                            int
	Prompt                                           *Review
}
type View struct {
	Version, Tray string
	HasKey        bool
	Focus         uint64
	States        map[string]State
}
type Settings struct {
	Config  Config
	HasKey  bool
	Warning string
}
type session struct {
	state       State
	cancel      context.CancelFunc
	work        string
	decision    chan bool
	liveFolders *notes.LiveFolders
	retry       chan struct{}
}
type startFunc func(context.Context, string, notes.Invite, *os.Root, *notes.Snapshot, func(notes.Event), ...*notes.Media) error
type Hub struct {
	mu          sync.Mutex
	saveMu      sync.Mutex
	path        paths
	cfg         Config
	sessions    map[string]*session
	focus       uint64
	tray        string
	closing     bool
	workers     sync.WaitGroup
	runner      startFunc
	keyRevision uint64
	hasKey      bool
}

func newHub(p paths) (*Hub, error) {
	cfg, e := p.load()
	if e != nil {
		return nil, e
	}
	h := &Hub{path: p, cfg: cfg, sessions: map[string]*session{}, runner: notes.Start, tray: "等待桌面托盘"}
	if cfg.Preferences.Remember {
		k, _ := p.loadKey(cfg.Preferences.Relay)
		h.hasKey = k != ""
	}
	return h, nil
}
func (h *Hub) settings(s *Settings) {
	s.Config = cloneConfig(h.cfg)
	h.hasKey = false
	s.Warning = ""
	if h.cfg.Preferences.Remember {
		key, e := h.path.loadKey(h.cfg.Preferences.Relay)
		h.hasKey = key != ""
		if e != nil {
			s.Warning = e.Error()
		}
	}
	s.HasKey = h.hasKey
}
func (h *Hub) Load(_ int, s *Settings) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.settings(s)
	return nil
}
func (h *Hub) Focus(_ int, out *int) error { h.mu.Lock(); defer h.mu.Unlock(); h.focus++; return nil }
func (h *Hub) View(active string, r *View) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	*r = View{Version: desk.Version, Focus: h.focus, Tray: h.tray, States: map[string]State{}}
	r.HasKey = h.hasKey
	for id, s := range h.sessions {
		v := s.state
		if id != active {
			v.Log = ""
			if v.Prompt != nil {
				v.Prompt = &Review{Request: v.Prompt.Request}
			}
		}
		r.States[id] = v
	}
	return nil
}

// Compare the session switches separately from each directory grant.
func sessionPolicy(v Permissions) Permissions {
	v.Folders = nil
	v.External = false
	return v
}
func grants(p *Project, v Permissions) []notes.FolderGrant {
	var out []notes.FolderGrant
	for i, f := range p.Folders {
		r := v.Folders[f.Path]
		if r.Exclude || f.External && !v.External {
			continue
		}
		out = append(out, notes.FolderGrant{Path: f.Path, External: f.External, MediaOnly: r.MediaOnly, Receive: r.Receive, Text: i == 0 && !v.Project && !r.MediaOnly})
	}
	return out
}
func (h *Hub) checkFolderSpecs(folders []FolderSpec) error {
	var roots []notes.Folder
	defer func() { closeFolders(roots) }()
	for _, f := range folders {
		p, e := filepath.EvalSymlinks(f.Path)
		if e != nil || p != f.Path || h.path.private(p) {
			return errors.New("请重新选择目录，应用私有目录不能共享")
		}
		r, e := os.OpenRoot(p)
		if e != nil {
			return e
		}
		roots = append(roots, notes.Folder{Root: r, External: f.External})
		if f.External {
			if e = notes.CheckExternal(r); e != nil {
				return e
			}
		}
	}
	return notes.ValidateFolders(roots)
}
func (h *Hub) Save(req Revision, out *Settings) error {
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	c := req.Config
	if e := c.validate(); e != nil {
		return e
	}
	type change struct {
		l       *notes.LiveFolders
		grants  []notes.FolderGrant
		policy  notes.LivePolicy
		session *session
	}
	var changes []change
	h.mu.Lock()
	ids := make([]string, 0, len(h.sessions))
	for id := range h.sessions {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	// Do not acquire a session's action lock while holding h.mu: a completed
	// action can be waiting to publish its local activity under that same lock.
	for _, id := range ids {
		s := h.sessions[id]
		if !s.state.Live {
			continue
		}
		p, a := h.cfg.find(id)
		q, b := c.find(id)
		if b == nil || a == nil {
			h.mu.Unlock()
			return errors.New("连接中不能移除 Agent")
		}
		changed := !reflect.DeepEqual(sessionPolicy(a.Policy), sessionPolicy(b.Policy))
		if s.state.Diagnostic && (len(q.Folders) == 0 || len(p.Folders) == 0 || p.Folders[0] != q.Folders[0] || b.Policy.Folders[q.Folders[0].Path].Exclude || b.Policy.Folders[q.Folders[0].Path].MediaOnly) {
			h.mu.Unlock()
			return errors.New("请先结束正在运行的旧版诊断，再调整它的主目录")
		}
		if !reflect.DeepEqual(p.Folders, q.Folders) {
			if e := h.checkFolderSpecs(q.Folders); e != nil {
				h.mu.Unlock()
				return e
			}
		}
		if !s.state.Diagnostic && (changed || !reflect.DeepEqual(grants(p, a.Policy), grants(q, b.Policy))) {
			next := grants(q, b.Policy)
			var granted []FolderSpec
			for _, g := range next {
				granted = append(granted, FolderSpec{Path: g.Path, External: g.External})
			}
			if e := h.checkFolderSpecs(granted); e != nil {
				h.mu.Unlock()
				return e
			}
			v := b.Policy
			policy := notes.LivePolicy{Project: v.Project, Build: v.Build, Programs: v.Programs, Media: v.Media}
			if v.Admin {
				policy.AdminContext = h.adminContext(context.Background(), s)
			}
			changes = append(changes, change{s.liveFolders, next, policy, s})
		}
	}
	if req.Key != "" && (c.Preferences.Relay == "" || !c.Preferences.Remember || req.Forget || !probe.ValidKey(req.Key)) {
		h.mu.Unlock()
		return errors.New("请启用本机保存并核对 64 位小写十六进制口令")
	}
	h.mu.Unlock()
	var plans []*notes.FolderPlan
	defer func() {
		for _, p := range plans {
			p.Abort()
		}
	}()
	for _, x := range changes {
		if x.l == nil {
			return errors.New("连接尚未就绪")
		}
		plan, e := x.l.PrepareAccess(x.grants, x.policy)
		if e != nil {
			return e
		}
		plans = append(plans, plan)
	}
	h.mu.Lock()
	if e := h.path.save(c); e != nil {
		h.mu.Unlock()
		return e
	}
	if c.Preferences.Relay != h.cfg.Preferences.Relay {
		h.keyRevision++
	}
	if req.Forget || !c.Preferences.Remember || req.Key != "" {
		h.keyRevision++
		if e := h.path.storeKey(c.Preferences.Relay, req.Key); e != nil {
			_ = h.path.save(h.cfg)
			h.mu.Unlock()
			return e
		}
	}
	h.cfg = cloneConfig(c)
	for id := range h.sessions {
		if _, a := c.find(id); a == nil {
			delete(h.sessions, id)
		}
	}
	h.settings(out)
	h.mu.Unlock()
	// All affected sessions were prepared successfully. No remote action in any
	// of them can begin until its plan is committed. Unchanged roots retain ids.
	for _, p := range plans {
		p.Commit()
	}
	if len(changes) > 0 {
		h.mu.Lock()
		for _, x := range changes {
			x.session.log("权限已更新 · 请重新查询目录和权限")
		}
		h.mu.Unlock()
	}
	return nil
}
func (h *Hub) Start(r StartRequest, out *State) error {
	h.saveMu.Lock()
	defer h.saveMu.Unlock()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return errors.New("后台正在退出")
	}
	p, a := h.cfg.find(r.ID)
	if a == nil || len(p.Folders) == 0 {
		return errors.New("请先选择项目目录")
	}
	if g := a.Policy.Folders[p.Folders[0].Path]; g.Exclude || g.MediaOnly {
		return errors.New("本 Agent 的主目录已排除或仅限媒体，请明确恢复主目录权限后再新建配对")
	}
	var invite notes.Invite
	var e error
	prefs := h.cfg.Preferences
	if prefs.Relay == "" {
		return errors.New("请在设置中填写并保存自己的中继地址")
	}
	if r.Diagnostic {
		if !probe.ValidPeer(prefs.ProbePeer) {
			return errors.New("旧版自检需在设置中填写验证公钥，常规配对请使用远程工具")
		}
		invite = notes.Invite{Relay: prefs.Relay, Work: prefs.ProbePeer}
	} else {
		invite, e = notes.ParseInvite(prefs.Relay, r.Code, time.Now())
		if e != nil {
			return e
		}
	}
	for id, s := range h.sessions {
		if s.state.Live && (id == r.ID || s.work == invite.Work) {
			return errors.New("此连接或配对码已在使用，请为另一个 Agent 生成独立配对码")
		}
	}
	key := strings.TrimSpace(r.Key)
	if key == "" && prefs.Remember {
		key, e = h.path.loadKey(h.cfg.Preferences.Relay)
		h.hasKey = key != ""
		if e != nil {
			return e
		}
	}
	if !probe.ValidKey(key) {
		return errors.New("请先在本机输入有效的 PROBE_KEY")
	}
	ctx, e := probe.WithProxy(context.Background(), prefs.ProxyMode, prefs.Proxy)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithCancel(ctx)
	s := &session{cancel: cancel, work: invite.Work, state: State{Live: true, Relay: prefs.Relay, Diagnostic: r.Diagnostic, Status: "正在连接"}}
	if !r.Diagnostic {
		s.state.Fingerprint = invite.Fingerprint()
		s.liveFolders = &notes.LiveFolders{}
	}
	h.sessions[r.ID] = s
	*out = s.state
	folders, policy, runner, revision := p.Folders, a.Policy, h.runner, h.keyRevision
	remember := prefs.Remember && r.Key != ""
	r.Key = ""
	r.Code = ""
	h.workers.Add(1)
	go func() {
		defer h.workers.Done()
		defer cancel()
		ready := func() {
			// Called under h.mu only after a successful device handshake.
			if remember && h.keyRevision == revision && h.cfg.Preferences.Remember {
				if err := h.path.storeKey(prefs.Relay, key); err != nil {
					s.log("连接成功，但无法在本机保存口令")
				} else {
					h.hasKey = true
					h.keyRevision++
				}
			}
			remember = false
			key = ""
		}
		err := h.run(ctx, s, folders, policy, invite, r, key, runner, ready)
		h.mu.Lock()
		defer h.mu.Unlock()
		s.state.Live = false
		s.state.Ready = false
		s.state.CanRetry = false
		s.retry = nil
		s.state.Prompt = nil
		s.state.Status = "已断开"
		s.work = ""
		if err != nil && ctx.Err() == nil {
			s.state.Failure = err.Error()
			s.state.Status = "已停止"
			s.log(err.Error())
		} else {
			s.log("会话已结束")
		}
	}()
	return nil
}
func (s *session) log(msg string) {
	t := time.Now().Format("15:04:05") + "   " + msg + "\n" + s.state.Log
	if len(t) > 18000 {
		t = t[:strings.LastIndexByte(t[:18000], '\n')+1]
	}
	s.state.Log = t
}
func (h *Hub) review(ctx context.Context, s *session, q Review) bool {
	ch := make(chan bool, 1)
	h.mu.Lock()
	if ctx.Err() != nil || s.state.Prompt != nil {
		h.mu.Unlock()
		return false
	}
	s.state.Prompt = &q
	s.decision = ch
	s.log("等待本机确认 · " + q.Title)
	h.mu.Unlock()
	defer func() { h.mu.Lock(); s.state.Prompt = nil; s.decision = nil; h.mu.Unlock() }()
	select {
	case v := <-ch:
		return v && ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}
func (h *Hub) Decide(d Decision, ok *bool) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[d.ID]
	if s == nil || s.state.Prompt == nil || d.Request != s.state.Prompt.Request || s.decision == nil {
		return errors.New("请求已经结束")
	}
	s.decision <- d.Accept
	s.decision = nil
	*ok = true
	return nil
}

// Retry is a local IPC action. A pending session retains its existing
// ticket and sequence in memory. A deliberate stop always wins.
func (h *Hub) Retry(id string, _ *int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.sessions[id]
	if h.closing || s == nil || !s.state.Live || !s.state.CanRetry || s.retry == nil {
		return errors.New("该连接当前不可重试")
	}
	s.state.CanRetry = false
	s.state.Status = "正在重连"
	s.retry <- struct{}{}
	return nil
}
func (h *Hub) waitRetry(ctx context.Context, s *session, message string) bool {
	h.mu.Lock()
	if h.closing || ctx.Err() != nil || !s.state.Live || s.state.Status == "正在断开" {
		h.mu.Unlock()
		return false
	}
	ch := make(chan struct{}, 1)
	s.retry = ch
	s.state.CanRetry = true
	s.state.Status = "等待重连"
	if deadline, ok := notes.IdleRetryDeadline(ctx); ok {
		message += " · 将自动重试，也可点尝试重连；最迟 " + deadline.Local().Format("15:04:05") + "，以中继租期为准"
	} else if deadline, ok := ctx.Deadline(); ok {
		message += " · 请在 " + deadline.Local().Format("15:04:05") + " 前尝试重连"
	}
	s.log(message)
	h.mu.Unlock()
	defer func() { h.mu.Lock(); s.retry = nil; s.state.CanRetry = false; h.mu.Unlock() }()
	select {
	case <-ctx.Done():
		return false
	case <-ch:
		return ctx.Err() == nil
	}
}
func (h *Hub) Stop(id string, _ *int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	for key, s := range h.sessions {
		if s.state.Live && (id == key || id == "*") {
			s.state.Status = "正在断开"
			s.state.CanRetry = false
			s.cancel()
		}
	}
	return nil
}
func (h *Hub) shutdown() {
	h.mu.Lock()
	h.closing = true
	h.mu.Unlock()
	h.Stop("*", nil)
	h.workers.Wait()
}
func (h *Hub) run(ctx context.Context, s *session, folders []FolderSpec, v Permissions, inv notes.Invite, r StartRequest, key string, runner startFunc, ready func()) error {
	var roots []notes.Folder
	var receive []*os.Root
	defer func() { closeFolders(roots) }()
	for i, f := range folders {
		rights := v.Folders[f.Path]
		if i > 0 && (rights.Exclude || f.External && !v.External) {
			continue
		}
		path, e := filepath.EvalSymlinks(f.Path)
		if e != nil || path != f.Path || h.path.private(path) {
			return fmt.Errorf("请重新选择目录 r%d，应用私有目录不能共享", i+1)
		}
		root, e := os.OpenRoot(path)
		if e != nil {
			return e
		}
		roots = append(roots, notes.Folder{Root: root, External: f.External, MediaOnly: rights.MediaOnly})
		if rights.Receive && !f.External {
			receive = append(receive, root)
		}
		if r.Diagnostic {
			break
		}
	}
	if len(roots) == 0 {
		return errors.New("没有可用目录")
	}
	if e := notes.ValidateFolders(roots); e != nil {
		return e
	}
	primary := roots[0].Root
	if r.Diagnostic {
		return probe.Connect(ctx, inv.Relay, inv.Work, key, func(c context.Context) (diagnostic.Receipt, error) { return desk.Measure(c, primary, nil) }, func(ev probe.Event) {
			h.mu.Lock()
			defer h.mu.Unlock()
			s.state.Count = ev.Count
			s.state.Status = "自检中"
			if ev.Stage == "ready" {
				ready()
			}
			s.log(fmt.Sprintf("自检 %d / 10 · %s", ev.Count, ev.Stage))
		})
	}
	ctx = notes.WithFolders(ctx, roots[1:])
	ctx = notes.WithLiveFolders(ctx, s.liveFolders)
	ctx = notes.WithRetry(ctx, func(wait context.Context, reason string) bool { return h.waitRetry(wait, s, reason) })
	ctx = notes.WithIdleRetryDelay(ctx, func() time.Duration {
		h.mu.Lock()
		defer h.mu.Unlock()
		return time.Duration(h.cfg.Preferences.retrySeconds()) * time.Second
	})
	ctx = notes.WithReceivers(ctx, receive...)
	if v.External {
		ctx = notes.WithExternal(ctx)
	}
	if v.Media {
		ctx = notes.WithMediaFolder(ctx)
	}
	if v.Programs {
		ctx = notes.WithProjectPrograms(ctx)
	}
	if v.Admin {
		ctx = h.adminContext(ctx, s)
	}
	var input *notes.Snapshot
	if v.Project {
		input = notes.Project(v.Build)
	} else if r.Document.Path != "" {
		doc, e := notes.Select(ctx, primary, r.Document.Path)
		if e != nil || doc.Digest() != r.Document.Digest {
			return errors.New("文档已变更，请重新选择")
		}
		input = doc
	}
	var media []*notes.Media
	defer func() { closeMedia(media) }()
	for i, m := range r.Media {
		item, e := notes.OpenMedia(ctx, m.Path, i+1)
		if e != nil {
			return e
		}
		media = append(media, item)
		if item.Digest != m.Digest {
			return errors.New("媒体已变化，请重新选择")
		}
	}
	return runner(ctx, key, inv, primary, input, func(ev notes.Event) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch ev.Stage {
		case "resumed":
			if ctx.Err() == nil {
				s.state.Status = "已连接"
				s.log("原会话已恢复")
			}
		case "ready":
			s.state.Ready = true
			ready()
			s.state.Status = "已连接"
			s.state.Folder = ev.Folder
			s.log("已授权 · " + inv.Fingerprint())
		case "sent":
			s.state.Count = ev.Count
		case "local", "partial", "batch":
			s.log(ev.Message)
		}
	}, media...)
}

func (h *Hub) adminContext(ctx context.Context, s *session) context.Context {
	ctx = notes.WithAdminRequests(ctx, func(c context.Context, id string, op notes.AdminAction) bool {
		return h.review(c, s, Review{id, op.Title, op.Effect, "/usr/bin/pkexec --disable-internal-agent\n" + op.Command(), nil})
	}, func(m string) { h.mu.Lock(); defer h.mu.Unlock(); s.log(m) })
	ctx = notes.WithProposals(ctx, func(c context.Context, id string, d notes.Proposal) bool {
		return h.review(c, s, Review{id, "核对命令草稿", "导入后请在本机检查参数。", d.Preview, &d})
	})

	return ctx
}
