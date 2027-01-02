package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"shadow.local/agent/internal/desk"
	"strings"
	"sync"
	"time"
)

// Each local handle is pinned before pairing. The sender only sees rN and
// the basename. An extra folder may opt out of code access entirely.
type Folder struct {
	External  bool
	Root      *os.Root
	MediaOnly bool
}
type extraKey struct{}

func WithFolders(ctx context.Context, folders []Folder) context.Context {
	return context.WithValue(ctx, extraKey{}, append([]Folder(nil), folders...))
}

// Check the actual directory identities, including ancestors. A symlink alias
// cannot turn an existing project into a second independent workspace.
func ValidateFolders(folders []Folder) error {
	type entry struct {
		info os.FileInfo
		path string
	}
	var entries []entry
	for _, f := range folders {
		if f.Root == nil {
			return errors.New("目录不可用")
		}
		p, e := filepath.EvalSymlinks(f.Root.Name())
		if e != nil {
			return e
		}
		p, e = filepath.Abs(p)
		if e != nil {
			return e
		}
		actual, e := f.Root.Stat(".")
		if e != nil {
			return e
		}
		st, e := os.Stat(p)
		if e != nil || !os.SameFile(st, actual) {
			return errors.New("目录位置已变化，请重新添加")
		}
		if !TextOK(p) || strings.ContainsAny(p, "\r\n\t") {
			return errors.New("目录名包含无效字符")
		}
		entries = append(entries, entry{actual, p})
	}
	for i, dir := range entries {
		for p := dir.path; ; p = filepath.Dir(p) {
			st, e := os.Stat(p)
			if e != nil {
				return e
			}
			for j, other := range entries {
				if i != j && os.SameFile(st, other.info) {
					return fmt.Errorf("r%d 和 r%d 重复或存在上下级关系，请选择独立目录", i+1, j+1)
				}
			}
			if filepath.Dir(p) == p {
				break
			}
		}
	}
	return nil
}

type rootEntry struct {
	id, name                    string
	w                           *Workspace
	mediaOnly                   bool
	receive                     *os.Root
	source                      *os.Root
	owned, restricted, textMode bool
}
type workset struct {
	admin    *adminSession
	roots    []rootEntry
	byID     map[string]*rootEntry
	pages    *transfer
	logBatch func(string)
	incoming *upload
	nextID   int
	hot      bool
}

func (s *workset) Close() {
	s.admin.close()
	s.clearUpload()
	for _, r := range s.roots {
		r.close()
	}
	s.pages = nil
}

func openSet(ctx context.Context, primary *os.Root, input *Snapshot, manual []*Media) (*workset, error) {
	extras, _ := ctx.Value(extraKey{}).([]Folder)
	share, _ := ctx.Value(mediaFolderKey{}).(bool)
	project := input != nil && input.project
	folders := append([]Folder{{Root: primary}}, extras...)
	if e := ValidateFolders(folders); e != nil {
		return nil, e
	}
	s := &workset{admin: newAdmin(ctx), byID: make(map[string]*rootEntry), nextID: len(folders) + 1}
	success := false
	defer func() {
		if !success {
			s.Close()
		}
	}()
	for i, f := range folders {
		if f.External {
			if !externalEnabled(ctx) {
				continue
			}
			if e := CheckExternal(f.Root); e != nil {
				return nil, e
			}
			r, e := f.Root.OpenRoot(".")
			if e != nil {
				return nil, e
			}
			w := &Workspace{root: r, external: true, etcOnly: f.Root.Name() == "/etc", Name: "."}
			s.roots = append(s.roots, rootEntry{id: fmt.Sprintf("r%d", i+1), name: filepath.Base(f.Root.Name()), w: w, source: f.Root})
			if e = w.refreshExternal(ctx); e != nil {
				return nil, e
			}
			continue
		}
		code := project && !f.MediaOnly
		put := receives(ctx, f.Root)
		if i > 0 && !code && !share && !put {
			continue
		}
		if share || code || put {
			if e := checkRoot(f.Root); e != nil {
				return nil, e
			}
		}
		id := fmt.Sprintf("r%d", i+1)
		var w *Workspace
		var e error
		if i == 0 || code {
			w, e = create(ctx, f.Root, input)
		} else {
			// Additional media-only folders never acquire a writable session directory.
			var r *os.Root
			r, e = f.Root.OpenRoot(".")
			if e == nil {
				w = &Workspace{root: r, Name: "."}
			}
		}
		if e != nil {
			return nil, fmt.Errorf("%s · %w", id, e)
		}
		if live, _ := ctx.Value(processKey{}).(bool); live && code {
			if err := checkProgramRoot(f.Root); err != nil {
				w.Close()
				return nil, fmt.Errorf("%s · %w", id, err)
			}
			w.programs = true
		}
		if i == 0 {
			w.media = manual
		}
		if share {
			w.folder = f.Root
		}
		name := ""
		if code || share || put {
			name = filepath.Base(f.Root.Name())
		}
		entry := rootEntry{id: id, name: name, w: w, mediaOnly: i > 0 && !code, source: f.Root, restricted: f.MediaOnly, textMode: i == 0 && !project}
		if put {
			entry.receive = f.Root
			w.canPut = true
		}
		s.roots = append(s.roots, entry)
	}
	s.reindex()
	if s.scope().Code != "ok" {
		return nil, errors.New("目录清单超出单次权限回执容量")
	}
	success = true
	return s, nil
}

func (s *workset) scope() Outcome {
	roots := make([]map[string]any, 0, len(s.roots))
	for _, r := range s.roots {
		w := r.w
		roots = append(roots, map[string]any{"id": r.id, "name": r.name, "project": w.project, "remove": w.project, "process": w.programs, "build": w.allowBuild, "files": len(w.docs), "media": len(w.media), "media_directory": w.folder != nil, "media_put": r.receive != nil, "external": w.external})
	}
	// Top-level compatibility fields always describe r1, never another
	// directory that moved into the first position. A retired r1 grants nothing.
	top := map[string]any{"id": "r1", "name": "", "project": false, "remove": false, "process": false, "build": false, "files": 0, "media": 0, "media_directory": false, "media_put": false, "external": false}
	for _, root := range roots {
		if root["id"] == "r1" {
			for k, v := range root {
				top[k] = v
			}
			break
		}
	}
	top["roots"] = roots
	top["batch"] = true
	if s.hot {
		top["hot_folders"] = true
		top["hot_permissions"] = true
	}
	top["admin_requests"] = s.admin != nil
	top["admin_actions"] = s.admin.catalog()
	top["admin_proposals"] = s.admin != nil && s.admin.preview != nil
	b, e := json.Marshal(top)
	if e != nil || len(b) > Frame {
		return fail("io_error")
	}
	return Outcome{Code: "ok", Exit: 0, Output: string(b), Rev: sum(string(b))}
}

var selector = regexp.MustCompile("^@r[1-9][0-9]{0,8}/")

func (a Action) split() (string, Action) {
	prefix := selector.FindString(a.File)
	if prefix == "" {
		return "", a
	}
	a.File = a.File[len(prefix):]
	return prefix[1 : len(prefix)-1], a
}

func (s *workset) one(ctx context.Context, request Action) Outcome {
	id, a := request.split()
	if id == "" {
		if a.Tool == "run" && a.Preset == "scope" {
			return s.scope()
		}
		if a.Tool == "run" && a.Preset == "version" {
			value := desk.Version + "\n"
			return Outcome{Code: "ok", Output: value, Rev: sum(value), Exit: 0}
		}
		if len(s.roots) > 1 {
			return fail("denied")
		}
		id = "r1"
	}
	r := s.byID[id]
	if r == nil {
		return fail("not_shared")
	}
	if r.mediaOnly && a.Tool != "media" && !(a.Tool == "run" && (a.Preset == "media" || a.Preset == "scope")) {
		return fail("denied")
	}
	if a.Tool == "process" && a.Preset == "start" && (r.w.process == nil || r.w.process.id != a.File) || a.Tool == "run" && (a.Preset == "build" || a.Preset == "test") {
		for _, root := range s.roots {
			if root.w.busy() {
				return fail("conflict")
			}
		}
	}
	return r.w.Perform(ctx, a)
}

func (s *workset) Perform(ctx context.Context, a Action) (r Outcome) {
	if ctx.Err() != nil {
		return fail("stopped")
	}
	if !a.Valid() {
		s.clearUpload()
		return fail("denied")
	}
	if a.Tool == "put" {
		s.pages = nil
		if id, _ := a.split(); id == "" {
			if r := s.byID["r1"]; r != nil && r.w.process.active() {
				return fail("conflict")
			}
		} else if r := s.byID[id]; r != nil && r.w.process.active() {
			return fail("conflict")
		}
		return s.put(ctx, a)
	}
	s.clearUpload()
	if a.Tool == "admin" {
		s.pages = nil
		return s.admin.handle(ctx, a)
	}
	if a.Tool != "batch" {
		s.pages = nil
		return s.one(ctx, a)
	}
	start := time.Now()
	defer func() { r.MS = min(30000, int(time.Since(start).Milliseconds())) }()
	return s.batch(ctx, a)
}

// FolderGrant is the local operator's desired directory grant. It is never
// deserialized from the wire. Selectors are immutable and never reused.
type FolderGrant struct {
	Path                               string
	External, MediaOnly, Receive, Text bool
}

// LivePolicy is constructed by the desktop backend only. A remote request
// cannot update it. AdminContext supplies local confirmation callbacks.
type LivePolicy struct {
	Project, Build, Programs, Media bool
	AdminContext                    context.Context
}

type liveFoldersKey struct{}
type LiveFolders struct {
	mu         sync.Mutex
	set        *workset
	ctx        context.Context
	policy     LivePolicy
	generation uint64
}

func WithLiveFolders(ctx context.Context, live *LiveFolders) context.Context {
	return context.WithValue(ctx, liveFoldersKey{}, live)
}
func (l *LiveFolders) bind(ctx context.Context, set *workset, input *Snapshot) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ctx, l.set = ctx, set
	l.policy.Project = input != nil && input.project
	l.policy.Build = l.policy.Project && input.allowBuild
	l.policy.Media, _ = ctx.Value(mediaFolderKey{}).(bool)
	l.policy.Programs, _ = ctx.Value(processKey{}).(bool)
	if set.admin != nil {
		l.policy.AdminContext = ctx
	}
	set.hot = true
}
func (l *LiveFolders) unbind() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.set = nil
}
func (l *LiveFolders) perform(ctx context.Context, a Action) (Outcome, func()) {
	l.mu.Lock()
	if l.set == nil {
		return fail("stopped"), l.mu.Unlock
	}
	return l.set.Perform(ctx, a), l.mu.Unlock
}

func (r rootEntry) close() {
	// The remote program may still have an isolated bind mount of this root.
	// Wait until it has actually stopped before retiring the grant.
	r.w.process.stop()
	r.w.Close()
	if r.owned {
		_ = r.source.Close()
	}
}
func (s *workset) reindex() {
	s.byID = make(map[string]*rootEntry, len(s.roots))
	for i := range s.roots {
		r := &s.roots[i]
		s.byID[r.id] = r
	}
}

// A prepared change holds the session's action lock until Commit or Abort.
// This lets the local configuration transaction validate every affected session
// before changing any of them, without racing a write, batch or media transfer.
type FolderPlan struct {
	live        *LiveFolders
	next, added []rootEntry
	nextID      int
	done        bool
	policy      LivePolicy
	admin       *adminSession
}

func (p *FolderPlan) Abort() {
	if p == nil || p.done {
		return
	}
	p.done = true
	if p.live.set != nil && p.admin != p.live.set.admin {
		p.admin.close()
	}
	for _, r := range p.added {
		if r.textMode && r.owned {
			r.w.Close()
			_ = r.source.Remove(r.w.Name) // only the fresh, empty text workspace
			_ = r.source.Close()
		} else {
			r.close()
		}
	}
	p.live.mu.Unlock()
}
func (p *FolderPlan) Commit() {
	if p == nil || p.done {
		return
	}
	p.done = true
	s := p.live.set
	// Cancel paginated responses and uploads on a changed authorization.
	// Already delivered bytes cannot be recalled, but no stale page is served.
	s.pages = nil
	s.clearUpload()
	old := make(map[*Workspace]rootEntry, len(s.roots))
	for _, r := range s.roots {
		old[r.w] = r
	}
	for i := range p.next {
		r := &p.next[i]
		if previous, ok := old[r.w]; ok {
			if (previous.receive != nil) != (r.receive != nil) {
				r.w.abort()
				r.w.canPut = r.receive != nil
			}
			delete(old, r.w)
		}
	}
	for _, r := range old {
		r.close()
	}
	if s.admin != p.admin {
		s.admin.close()
		s.admin = p.admin
	}
	p.live.policy = p.policy
	p.live.generation++
	s.roots, s.nextID = p.next, p.nextID
	s.reindex()
	p.live.mu.Unlock()
}

func (l *LiveFolders) Prepare(grants []FolderGrant) (*FolderPlan, error) {
	return l.prepare(grants, nil)
}
func (l *LiveFolders) PrepareAccess(grants []FolderGrant, policy LivePolicy) (*FolderPlan, error) {
	return l.prepare(grants, &policy)
}
func (l *LiveFolders) prepare(grants []FolderGrant, desired *LivePolicy) (plan *FolderPlan, err error) {
	l.mu.Lock()
	p := &FolderPlan{live: l}
	defer func() {
		if err != nil {
			p.Abort()
		}
	}()
	s := l.set
	if s == nil || l.ctx.Err() != nil {
		return nil, errors.New("连接尚未就绪或正在断开，请稍后调整目录")
	}
	p.nextID = s.nextID
	ctx := l.ctx
	p.policy, p.admin = l.policy, s.admin
	if desired != nil {
		p.policy = *desired
	}
	share, code, live := p.policy.Media, p.policy.Project, p.policy.Programs
	if (!code && (live || p.policy.Build)) || (live && p.policy.AdminContext != nil) {
		return nil, errors.New("项目运行权限组合无效")
	}
	if p.policy.AdminContext == nil {
		p.admin = nil
	} else if p.admin == nil {
		p.admin = newAdmin(p.policy.AdminContext)
		if p.admin == nil {
			return nil, errors.New("当前平台不支持管理员请求")
		}
	}
	existing := make(map[string]rootEntry, len(s.roots))
	for _, r := range s.roots {
		existing[r.source.Name()] = r
	}
	var roots []Folder
	seen := map[string]bool{}
	for _, g := range grants {
		if seen[g.Path] {
			return nil, errors.New("目录重复")
		}
		seen[g.Path] = true
		textMode := g.Text && !code && !g.MediaOnly && !g.External
		if !g.External && !(code && !g.MediaOnly) && !share && !g.Receive && !textMode {
			continue
		}
		wantProject := code && !g.MediaOnly && !g.External
		// A changed workspace is retired rather than allowing a stale selector
		// to gain capabilities or read pages from a previous grant.
		if r, ok := existing[g.Path]; ok && r.w.external == g.External && r.restricted == g.MediaOnly && r.textMode == textMode &&
			r.w.project == wantProject && r.w.programs == (wantProject && live) &&
			r.w.allowBuild == (wantProject && p.policy.Build) && (r.w.folder != nil) == (share && !g.External) {
			// Even unchanged paths must still refer to the original pinned inode.
			if g.Receive && !g.External {
				if e := checkRoot(r.source); e != nil {
					return nil, e
				}
				r.receive = r.source
			} else {
				r.receive = nil
			}
			p.next = append(p.next, r)
			roots = append(roots, Folder{Root: r.source, External: g.External, MediaOnly: g.MediaOnly})
			continue
		}
		canonical, e := filepath.EvalSymlinks(g.Path)
		if e != nil || canonical != g.Path {
			return nil, errors.New("目录位置已变化，请重新选择")
		}
		src, e := os.OpenRoot(g.Path)
		if e != nil {
			return nil, e
		}
		if old, ok := existing[g.Path]; ok {
			a, ae := old.source.Stat(".")
			b, be := src.Stat(".")
			if ae != nil || be != nil || !os.SameFile(a, b) {
				src.Close()
				return nil, errors.New("目录位置已变化，请移除后重新添加")
			}
		}
		id := fmt.Sprintf("r%d", p.nextID)
		if p.nextID > 999999999 {
			src.Close()
			return nil, errors.New("目录编号已用完，请重新配对")
		}
		p.nextID++
		var w *Workspace
		if g.External {
			if e = CheckExternal(src); e == nil {
				var root *os.Root
				root, e = src.OpenRoot(".")
				if e == nil {
					w = &Workspace{root: root, external: true, etcOnly: g.Path == "/etc", Name: "."}
					e = w.refreshExternal(ctx)
				}
			}
		} else {
			e = checkRoot(src)
			if e == nil && code && !g.MediaOnly {
				if live {
					e = checkProgramRoot(src)
				}
				if e == nil {
					w, e = create(ctx, src, Project(p.policy.Build))
					if w != nil {
						w.programs = live
					}
				}
			} else if e == nil && textMode {
				w, e = create(ctx, src, nil) // fresh text slots; never copy the prior primary document/media
			} else if e == nil {
				var root *os.Root
				root, e = src.OpenRoot(".")
				if e == nil {
					w = &Workspace{root: root, Name: "."}
				}
			}
			if w != nil && share {
				w.folder = src
			}
		}
		if e != nil {
			if w != nil {
				w.Close()
			}
			src.Close()
			return nil, fmt.Errorf("%s · %w", id, e)
		}
		r := rootEntry{id: id, name: filepath.Base(g.Path), w: w, mediaOnly: !g.External && !(code && !g.MediaOnly) && !textMode, source: src, owned: true, restricted: g.MediaOnly, textMode: textMode}
		if g.Receive && !g.External {
			r.receive = src
			w.canPut = true
		}
		p.added = append(p.added, r)
		p.next = append(p.next, r)
		roots = append(roots, Folder{Root: src, External: g.External, MediaOnly: g.MediaOnly})
	}
	if e := ValidateFolders(roots); e != nil {
		return nil, e
	}
	preview := &workset{roots: p.next, admin: p.admin, hot: s.hot}
	if preview.scope().Code != "ok" {
		return nil, errors.New("目录清单超出单次权限回执容量")
	}
	return p, nil
}
