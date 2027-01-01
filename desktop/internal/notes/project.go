package notes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// project/ is a wire prefix, never a host path.
var part = regexp.MustCompile(`^[A-Za-z0-9_\x{4e00}-\x{9fff}][A-Za-z0-9_+ .\x{4e00}-\x{9fff}-]*$`)
var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9]) *(\.|$)`)

func projectPath(name string) bool {
	if !strings.HasPrefix(name, "project/") || len(name) > 240 {
		return false
	}
	for _, s := range strings.Split(name[8:], "/") {
		if !part.MatchString(s) || reserved.MatchString(s) || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
			return false
		}
	}
	return true
}

func (w *Workspace) parents(name string, makeDirs bool) error {
	dir := ""
	items := strings.Split(name, "/")
	for _, s := range items[:len(items)-1] {
		dir = path.Join(dir, s)
		st, e := w.root.Lstat(dir)
		if makeDirs && errors.Is(e, os.ErrNotExist) {
			if e = w.root.Mkdir(dir, 0700); e != nil {
				return e
			}
			st, e = w.root.Lstat(dir)
		}
		if e != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("目录已变更")
		}
	}
	return nil
}

func allowed(rel string) bool {
	if !projectPath("project/"+rel) || !sourceText(path.Base(rel)) {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if excluded(part) {
			return false
		}
	}
	return true
}

var regexpShadowSession = regexp.MustCompile(`^shadow-[0-9a-f]{12}$`)

func excluded(n string) bool {
	n = strings.ToLower(n)
	if strings.HasPrefix(n, ".") || strings.HasPrefix(n, "shadow-backup-") || regexpShadowSession.MatchString(n) || strings.Contains(n, "credential") || strings.Contains(n, "secret") || strings.HasPrefix(n, "id_rsa") {
		return true
	}
	switch n {
	case "node_modules", "__pycache__", "target", "build", "dist", "venv", "env", "auth.json", "key.json", "tokens.json":
		return true
	}
	return false
}
func checkRoot(parent *os.Root) error {
	full, err := filepath.EvalSymlinks(parent.Name())
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	if full == "/" || full == home || full == "/home" || full == "/etc" || full == "/usr" || full == "/var" || full == "/tmp" {
		return errors.New("请选择具体的工作子目录")
	}
	return nil
}
func openProject(ctx context.Context, parent *os.Root, allowBuild bool) (*Workspace, error) {
	if err := checkRoot(parent); err != nil {
		return nil, err
	}
	r, e := parent.OpenRoot(".")
	if e != nil {
		return nil, e
	}
	w := &Workspace{root: r, Name: ".", docs: make(map[string]string), project: true, allowBuild: allowBuild}
	e = fs.WalkDir(r.FS(), ".", func(rel string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if excluded(d.Name()) || !projectPath("project/"+rel) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !allowed(rel) {
			return nil
		}
		if w.parents(rel, false) != nil {
			return errors.New("项目路径已变化")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !singleLink(info) {
			return nil
		}
		rev, _, err := copyChecked(ctx, r, rel, io.Discard)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if strings.HasSuffix(strings.ToLower(rel), ".ts") {
				return nil
			}
			return errors.New("无法校验项目文本 " + rel + "，请检查 UTF-8 编码和文件状态")
		}
		w.docs[rel] = rev
		return nil
	})
	if e != nil {
		w.Close()
		return nil, e
	}
	return w, nil
}
func (w *Workspace) projectNames() []string {
	names := make([]string, 0, len(w.docs))
	for name := range w.docs {
		names = append(names, "project/"+name)
	}
	sort.Strings(names)
	return names
}

// Preserve the pre-edit version once per path and session, outside the shared list.
func (w *Workspace) backup(ctx context.Context, name, rev string) error {
	if w.saved == nil {
		w.saved = map[string]bool{}
		w.backups = "Shadow-backup-" + time.Now().Format("20060102-150405") + "-" + nonce(4)
		if err := w.root.Mkdir(w.backups, 0700); err != nil {
			return err
		}
	}
	if w.saved[name] {
		return nil
	}
	to := w.backups + "/" + name
	if err := w.parents(to, true); err != nil {
		return err
	}
	out, err := w.root.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	got, _, err := copyChecked(ctx, w.root, name, out)
	if err = errors.Join(err, out.Sync(), out.Close()); err != nil || got != rev {
		_ = w.root.Remove(to)
		return errors.New("原文件发生变化")
	}
	w.saved[name] = true
	return nil
}
func sourceText(name string) bool {
	switch strings.ToLower(name) {
	case "makefile", "gnumakefile", "dockerfile", "license", "readme":
		return true
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".txt", ".md", ".rst", ".lock", ".cfg", ".ini", ".gradle", ".kts", ".proto", ".cxx", ".hxx", ".ipp", ".inl", ".s", ".asm", ".cu", ".cuh", ".ipynb", ".m", ".mm", ".fs", ".f90", ".jl", ".vuex", ".svg", ".less", ".scss", ".ps1", ".csv", ".tsv", ".c", ".h", ".cc", ".cpp", ".hpp", ".cs", ".go", ".mod", ".sum", ".rs", ".py", ".java", ".kt", ".swift", ".js", ".mjs", ".ts", ".jsx", ".tsx", ".css", ".html", ".xml", ".ui", ".json", ".yaml", ".yml", ".toml", ".sh", ".sql", ".vue", ".svelte", ".lua", ".rb", ".php", ".r", ".cmake", ".dart", ".tex", ".zig":
		return true
	}
	return false
}
func (w *Workspace) scope() Outcome {
	b, _ := json.Marshal(map[string]any{"project": w.project, "remove": w.project, "process": w.programs, "build": w.allowBuild, "files": len(w.docs), "media": len(w.media), "media_directory": w.folder != nil, "external": w.external, "media_put": w.canPut})
	return Outcome{Code: "ok", Output: string(b), Rev: sum(string(b)), Exit: 0}
}
func (w *Workspace) listProject(a Action) Outcome {
	if a.Offset == 0 {
		w.abort()
		body := strings.Join(w.projectNames(), "\n")
		w.active = &transfer{tool: "list", listing: body, rev: sum(body)}
	}
	t := w.active
	if t == nil || t.tool != "list" || a.Offset != t.offset {
		return fail("conflict")
	}
	n := len(t.listing)
	if n > Frame {
		n = strings.LastIndexByte(t.listing[:Frame], '\n') + 1
	}
	out := Outcome{Code: "ok", Exit: -1, Output: t.listing[:n], More: n < len(t.listing)}
	if out.More || a.Offset > 0 {
		out.Rev = t.rev
	}
	t.listing = t.listing[n:]
	t.offset += int64(n)
	return out
}

// Keep the actual removed version even when a previous edit in this session
// already saved a different pre-edit revision. No recursive or permanent unlink.
func (w *Workspace) removeProject(ctx context.Context, a Action) Outcome {
	if !w.project || w.external || !allowed(a.File) {
		return fail("denied")
	}
	if w.busy() || w.parents(a.File, false) != nil || !w.unchanged(ctx, a.File, a.Base) {
		return fail("conflict")
	}
	before, e := w.root.Lstat(a.File)
	if e != nil || !before.Mode().IsRegular() || !singleLink(before) {
		return fail("conflict")
	}
	dir := "Shadow-backup-removed-" + time.Now().Format("20060102-150405") + "-" + nonce(6)
	if w.root.Mkdir(dir, 0700) != nil {
		return fail("io_error")
	}
	target := dir + "/" + a.File
	if w.parents(target, true) != nil {
		return fail("io_error")
	}
	after, e := w.root.Lstat(a.File)
	if e != nil || !os.SameFile(before, after) || !sameChangeTime(before, after) || !w.unchanged(ctx, a.File, a.Base) {
		return fail("conflict")
	}
	if ctx.Err() != nil {
		return fail("stopped")
	}
	if w.root.Rename(a.File, target) != nil {
		return fail("io_error")
	}
	delete(w.docs, a.File)
	moved, e := w.root.Lstat(target)
	if e != nil || !os.SameFile(before, moved) || !singleLink(moved) {
		return fail("conflict")
	}
	rev, _, e := copyChecked(ctx, w.root, target, io.Discard)
	if e != nil || rev != a.Base {
		return fail("conflict")
	}
	return Outcome{Code: "ok", Rev: rev, Exit: -1}
}
