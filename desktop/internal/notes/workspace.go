// Package notes handles text documents in an operator-authorized session.
// A peer names logical files only. Local source paths stay on the computer.
package notes

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"

	"strings"
	"time"
	"unicode/utf8"

	"shadow.local/agent/internal/desk"
)

const Frame = 128 << 10
const Input = "input.txt"
const Draft = "draft.txt"
const Result = "result.txt"

type Action struct {
	Tool   string `json:"tool"`
	File   string `json:"file"`
	Preset string `json:"preset"`
	Base   string `json:"base"`
	Text   string `json:"text"`
	Offset int64  `json:"offset"`
	More   bool   `json:"more"`
}
type Outcome struct {
	Code   string `json:"code"`
	Output string `json:"output"`
	Rev    string `json:"rev"`
	Exit   int    `json:"exit"`
	MS     int    `json:"ms"`
	More   bool   `json:"more"`
}

func sum(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func nonce(n int) string  { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func isHex(s string, n int) bool {
	if len(s) != 2*n || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
func plain(c rune) bool { return c >= 32 && c != 127 || c == '\r' || c == '\n' || c == '\t' }
func TextOK(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, c := range s {
		if !plain(c) {
			return false
		}
	}
	return true
}
func slot(s string) bool { return s == Input || s == Draft || s == Result || projectPath(s) }
func (a Action) Valid() bool {
	if a.Tool == "admin" {
		return a.validAdmin()
	}
	if a.Tool == "batch" {
		_, ok := a.batchActions()
		return ok
	}
	_, a = a.split()
	return a.validLocal()
}
func (a Action) validLocal() bool {
	if a.Offset < 0 || a.Offset > 1<<53-1 {
		return false
	}
	if a.Tool == "process" {
		_, ok := a.programArgs()
		return ok
	}
	if a.Tool == "put" {
		return a.validPut()
	}
	if a.Tool == "remove" {
		return projectPath(a.File) && a.Text == "" && a.Preset == "" && !a.More && a.Offset == 0 && isHex(a.Base, 32)
	}
	if a.Tool == "write" {
		return (a.File == Draft || a.File == Result || projectPath(a.File)) && a.Preset == "" && (a.Base == "new" || isHex(a.Base, 32)) && len(a.Text) <= Frame && TextOK(a.Text) && (a.Text != "" || !a.More && a.Offset == 0)
	}
	if a.Base != "" || a.Text != "" || a.More {
		return false
	}
	switch a.Tool {
	case "media":
		return a.validMedia()
	case "list":
		return a.File == "" && a.Preset == ""
	case "read":
		return slot(a.File) && a.Preset == ""
	case "run":
		if a.Preset == "media" {
			return a.File == ""
		}
		if a.Preset == "refresh" || a.Preset == "scope" || a.Preset == "version" || jobPreset(a.Preset) {
			return a.File == "" && a.Offset == 0
		}
		return (a.Preset == "sort" || a.Preset == "stats" && a.Offset == 0) && slot(a.File)
	}
	return false
}
func (a Action) Label() string {
	if a.Tool == "admin" && a.validAdmin() {
		return "管理员请求 · " + a.Preset + " · " + a.File[:8]
	}
	if a.Tool == "batch" {
		if a.Offset > 0 {
			return "读取批量回执"
		}
		calls, _ := a.batchActions()
		return fmt.Sprintf("批量请求 · 共 %d 项", len(calls))
	}
	if id, local := a.split(); id != "" {
		return id + " · " + local.localLabel()
	}
	return a.localLabel()
}
func (a Action) localLabel() string {
	switch a.Tool {
	case "list":
		return "列出会话文件"
	case "put":
		return "接收媒体 " + a.File
	case "media":
		return "读取媒体 " + a.File + " " + a.Preset
	case "read":
		return "读取 " + a.File
	case "process":
		verb := map[string]string{"start": "启动", "status": "查询", "cancel": "停止"}[a.Preset]
		return verb + "项目程序 " + a.File[:min(8, len(a.File))]
	case "remove":
		return "移入本机备份 " + a.File
	case "write":
		return "写入 " + a.File
	case "run":
		return "运行 " + a.Preset + " " + a.File
	}
	return "未知请求"
}

// Frame boundaries are always UTF-8 boundaries. Lookahead disambiguates EOF
// at exact multiples of Frame. Readers need at least Frame+1 bytes of space.
func next(r *bufio.Reader) (string, bool, error) {
	p, e := r.Peek(Frame + 1)
	if e != nil && !errors.Is(e, io.EOF) {
		return "", false, e
	}
	n := len(p)
	if n > Frame {
		n = Frame
		for n > 0 && !utf8.RuneStart(p[n]) {
			n--
		}
		if n < Frame-3 {
			return "", false, errors.New("无效的 UTF-8 文本")
		}
	}
	s := string(p[:n])
	if !TextOK(s) {
		return "", false, errors.New("只支持普通 UTF-8 文本")
	}
	if _, e = r.Discard(n); e != nil {
		return "", false, e
	}
	return s, n < len(p), nil
}

type Snapshot struct {
	local, body, rev    string
	project, allowBuild bool
	Size                int64
}

func Project(build bool) *Snapshot { return &Snapshot{project: true, allowBuild: build} }
func FromText(text string) *Snapshot {
	return &Snapshot{body: text, rev: sum(text), Size: int64(len(text))}
}

// Select is called only by the local share button. Recheck this exact content
// when the operator authorizes the session. No path is received over the wire.
func Select(ctx context.Context, parent *os.Root, name string) (*Snapshot, error) {
	rev, n, e := copyChecked(ctx, parent, name, io.Discard)
	if e != nil {
		return nil, e
	}
	return &Snapshot{local: name, rev: rev, Size: n}, nil
}
func copyChecked(ctx context.Context, root *os.Root, name string, out io.Writer) (string, int64, error) {
	f, info, e := desk.OpenRegular(root, name)
	if e != nil {
		return "", 0, e
	}
	defer f.Close()
	h := sha256.New()
	writer := io.MultiWriter(out, h)
	r := bufio.NewReaderSize(io.LimitReader(f, info.Size()+1), Frame+1)
	var total int64
	for {
		if e := ctx.Err(); e != nil {
			return "", 0, e
		}
		text, more, e := next(r)
		if e != nil {
			return "", 0, e
		}
		if _, e = io.WriteString(writer, text); e != nil {
			return "", 0, e
		}
		total += int64(len(text))
		if !more {
			break
		}
	}
	end, e := root.Lstat(name)
	if e != nil || total != info.Size() || end.Size() != total || !os.SameFile(end, info) || !end.ModTime().Equal(info.ModTime()) {
		return "", 0, desk.ErrConflict
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

type transfer struct {
	listing                  string
	tool, file, preset, base string
	offset                   int64
	tmp                      *os.File
	stage                    string
	hash                     hash.Hash
	reader                   *bufio.Reader
	rev                      string
}
type Workspace struct {
	programs            bool
	process             *program
	used                map[string]bool
	etcOnly             bool
	external            bool
	canPut              bool
	media               []*Media
	folder              *os.Root
	catalog             map[string]*Media
	completedID         string
	completedSum        []byte
	project, allowBuild bool
	backups             string
	saved               map[string]bool
	task                *buildTask
	root                *os.Root
	Name                string
	docs                map[string]string
	active              *transfer
}

func New(parent *os.Root, input *Snapshot) (*Workspace, error) {
	return create(context.Background(), parent, input)
}
func create(ctx context.Context, parent *os.Root, input *Snapshot) (*Workspace, error) {
	if input != nil && input.project {
		return openProject(ctx, parent, input.allowBuild)
	}
	dir := "Shadow-" + nonce(6)
	if e := parent.Mkdir(dir, 0700); e != nil {
		return nil, e
	}
	root, e := parent.OpenRoot(dir)
	if e != nil {
		_ = parent.Remove(dir)
		return nil, e
	}
	w := &Workspace{root: root, Name: dir, docs: make(map[string]string)}
	if input != nil {
		f, err := root.OpenFile(Input, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			var rev string
			if input.local != "" {
				rev, _, err = copyChecked(ctx, parent, input.local, f)
			} else if TextOK(input.body) {
				_, err = f.WriteString(input.body)
				rev = sum(input.body)
			} else {
				err = errors.New("只支持 UTF-8 文本")
			}
			if err == nil && rev != input.rev {
				err = desk.ErrConflict
			}
			if err == nil {
				err = f.Sync()
			}
			err = errors.Join(err, f.Close())
			if err != nil {
				_ = root.Remove(Input)
			}
		}
		if err != nil {
			w.Close()
			_ = parent.Remove(dir)
			return nil, fmt.Errorf("共享副本创建失败，请重新选择文件。%w", err)
		}
		w.docs[Input] = input.rev
	}
	return w, nil
}
func (w *Workspace) abort() {
	t := w.active
	if t == nil {
		return
	}
	if t.tmp != nil {
		_ = t.tmp.Close()
	}
	if t.stage != "" {
		_ = w.root.Remove(t.stage)
	}
	w.active = nil
}
func (w *Workspace) Close()    { w.stopTask(); w.abort(); w.root.Close(); clear(w.docs) }
func fail(code string) Outcome { return Outcome{Code: code, Exit: -1} }
func (w *Workspace) initTemp(t *transfer) error {
	t.stage = ".partial-" + nonce(16)
	f, err := w.root.OpenFile(t.stage, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		t.stage = ""
		return err
	}
	t.tmp = f
	return nil
}
func (w *Workspace) unchanged(ctx context.Context, name, base string) bool {
	rev, ok := w.docs[name]
	if !ok {
		_, e := w.root.Lstat(name)
		return base == "new" && errors.Is(e, os.ErrNotExist)
	}
	if rev != base {
		return false
	}
	now, _, e := copyChecked(ctx, w.root, name, io.Discard)
	return e == nil && now == rev
}
func (w *Workspace) write(ctx context.Context, a Action, t *transfer) Outcome {
	if a.Offset == 0 {
		if w.parents(a.File, true) != nil || !w.unchanged(ctx, a.File, a.Base) {
			return fail("conflict")
		}
		if w.initTemp(t) != nil {
			return fail("io_error")
		}
		t.hash = sha256.New()
	}
	if _, e := io.WriteString(io.MultiWriter(t.tmp, t.hash), a.Text); e != nil {
		return fail("io_error")
	}
	t.offset += int64(len(a.Text))
	if a.More {
		return Outcome{Code: "ok", Exit: -1, More: true}
	}
	if w.project && a.Base != "new" {
		st, e := w.root.Lstat(a.File)
		if e != nil || !singleLink(st) || !st.Mode().IsRegular() {
			return fail("conflict")
		}
		if t.tmp.Chmod(st.Mode().Perm()) != nil {
			return fail("io_error")
		}
		if w.backup(ctx, a.File, a.Base) != nil {
			return fail("conflict")
		}
	}
	if e := t.tmp.Sync(); e != nil {
		return fail("io_error")
	}
	if e := t.tmp.Close(); e != nil {
		return fail("io_error")
	}
	t.tmp = nil
	rev := hex.EncodeToString(t.hash.Sum(nil))
	check, n, e := copyChecked(ctx, w.root, t.stage, io.Discard)
	if e != nil || check != rev || n != t.offset || w.parents(a.File, false) != nil || !w.unchanged(ctx, a.File, a.Base) {
		return fail("conflict")
	}
	if ctx.Err() != nil {
		return fail("stopped")
	}
	// Stage on the same volume. Link is atomic and cannot overwrite an unseen
	// destination. Rename replaces only the revision checked directly above.
	if a.Base == "new" {
		e = w.root.Link(t.stage, a.File)
	} else {
		e = w.root.Rename(t.stage, a.File)
	}
	if errors.Is(e, os.ErrExist) {
		return fail("conflict")
	}
	if e != nil {
		return fail("io_error")
	}
	w.docs[a.File] = rev
	return Outcome{Code: "ok", Exit: -1, Rev: rev}
}
func (w *Workspace) fetch(ctx context.Context, a Action, t *transfer) Outcome {
	if a.Offset == 0 {
		rev, ok := w.docs[a.File]
		if !ok && a.File != "" {
			return fail("not_shared")
		}
		if w.initTemp(t) != nil {
			return fail("io_error")
		}
		if a.File != "" {
			if w.parents(a.File, false) != nil {
				return fail("conflict")
			}
			got, _, err := copyChecked(ctx, w.root, a.File, t.tmp)
			if err != nil || got != rev {
				return fail("conflict")
			}
			if _, err = t.tmp.Seek(0, 0); err != nil {
				return fail("io_error")
			}
			t.rev = got
		}
		if a.Tool == "run" {
			old := t.tmp
			prev := t.stage
			defer func() { old.Close(); _ = w.root.Remove(prev) }()
			if w.initTemp(t) != nil {
				return fail("io_error")
			}
			h := sha256.New()
			if e := preset(ctx, a.Preset, old, io.MultiWriter(t.tmp, h)); e != nil {
				if ctx.Err() != nil {
					return fail("stopped")
				}
				return fail("command_failed")
			}
			t.rev = hex.EncodeToString(h.Sum(nil))
			if _, e := t.tmp.Seek(0, 0); e != nil {
				return fail("io_error")
			}
		}
		t.reader = bufio.NewReaderSize(t.tmp, Frame+1)
	}
	text, more, e := next(t.reader)
	if e != nil {
		return fail("io_error")
	}
	t.offset += int64(len(text))
	exit := -1
	if a.Tool == "run" {
		exit = 0
	}
	return Outcome{Code: "ok", Output: text, Rev: t.rev, Exit: exit, More: more}
}

// There is only one active transfer. Aborting a partial upload never publishes it.
func (w *Workspace) Perform(ctx context.Context, a Action) (r Outcome) {
	started := time.Now()
	defer func() {
		r.MS = min(30000, int(time.Since(started).Round(time.Millisecond).Milliseconds()))
		if !r.More {
			w.abort()
		}
	}()
	if ctx.Err() != nil {
		return fail("stopped")
	}
	if a.Tool == "put" || !a.validLocal() {
		return fail("denied")
	}
	if a.Tool == "process" {
		return w.handleProgram(ctx, a)
	}
	if w.external {
		return w.externalAction(ctx, a)
	}
	if a.Tool == "media" || a.Tool == "run" && a.Preset == "media" {
		return w.mediaResult(ctx, a)
	}
	if a.Tool == "run" && a.Preset == "scope" {
		return w.scope()
	}
	if a.Tool == "run" && a.Preset == "refresh" {
		if !w.project {
			return fail("denied")
		}
		if w.busy() {
			return fail("conflict")
		}
		w.abort()
		next, err := openProject(ctx, w.root, w.allowBuild)
		if err != nil {
			return fail("io_error")
		}
		w.docs = next.docs
		next.docs = nil
		next.Close()
		return w.scope()
	}
	if a.Tool == "run" && jobPreset(a.Preset) {
		if !w.project || !w.allowBuild {
			return fail("denied")
		}
		return w.handleJob(ctx, a.Preset)
	}
	if w.project {
		if a.Tool == "list" {
			return w.listProject(a)
		}
		if a.File != "" {
			if !projectPath(a.File) {
				return fail("denied")
			}
			a.File = strings.TrimPrefix(a.File, "project/")
			if !allowed(a.File) {
				return fail("denied")
			}
			if a.Tool == "remove" {
				return w.removeProject(ctx, a)
			}
			if a.Tool == "write" && w.busy() {
				return fail("conflict")
			}
		}
	} else if projectPath(a.File) {
		return fail("denied")
	}
	if a.Offset == 0 {
		w.abort()
		w.active = &transfer{tool: a.Tool, file: a.File, preset: a.Preset, base: a.Base}
	}
	t := w.active
	if t == nil || t.tool != a.Tool || t.file != a.File || t.preset != a.Preset || t.base != a.Base || t.offset != a.Offset {
		return fail("conflict")
	}
	switch a.Tool {
	case "list":
		var names []string
		for _, s := range []string{Input, Draft, Result} {
			if _, ok := w.docs[s]; ok {
				names = append(names, s)
			}
		}
		return Outcome{Code: "ok", Output: strings.Join(names, "\n"), Exit: -1}
	case "write":
		return w.write(ctx, a, t)
	case "read", "run":
		return w.fetch(ctx, a, t)
	}
	return fail("denied")
}
