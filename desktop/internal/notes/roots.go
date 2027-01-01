package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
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
	id, name  string
	w         *Workspace
	mediaOnly bool
	receive   *os.Root
}
type workset struct {
	admin    *adminSession
	roots    []rootEntry
	byID     map[string]*rootEntry
	pages    *transfer
	logBatch func(string)
	incoming *upload
}

func (s *workset) Close() {
	s.admin.close()
	s.clearUpload()
	for _, r := range s.roots {
		r.w.Close()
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
	s := &workset{admin: newAdmin(ctx), byID: make(map[string]*rootEntry)}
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
			s.roots = append(s.roots, rootEntry{id: fmt.Sprintf("r%d", i+1), name: filepath.Base(f.Root.Name()), w: w})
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
		entry := rootEntry{id: id, name: name, w: w, mediaOnly: i > 0 && !code}
		if put {
			entry.receive = f.Root
			w.canPut = true
		}
		s.roots = append(s.roots, entry)
	}
	for i := range s.roots {
		r := &s.roots[i]
		s.byID[r.id] = r
	}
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
	top := make(map[string]any)
	for k, v := range roots[0] {
		top[k] = v
	}
	top["roots"] = roots
	top["batch"] = true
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
		if len(s.roots) > 1 && !(a.Tool == "run" && a.Preset == "version") {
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
			if s.roots[0].w.process.active() {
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
