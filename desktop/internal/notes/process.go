package notes

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

type processKey struct{}

func WithProjectPrograms(ctx context.Context) context.Context {
	return context.WithValue(ctx, processKey{}, true)
}
func checkProgramRoot(root *os.Root) error {
	if runtime.GOOS != "linux" || os.Getuid() == 0 || os.Geteuid() != os.Getuid() {
		return errors.New("自主运行需要 Linux 普通账户")
	}
	if e := checkRoot(root); e != nil {
		return e
	}
	p, e := filepath.Abs(root.Name())
	if e != nil {
		return e
	}
	p, e = filepath.EvalSymlinks(p)
	if e != nil {
		return e
	}
	home, _ := os.UserHomeDir()
	if filepath.Dir(p) == "/" || p == home || strings.HasPrefix(home, p+"/") {
		return errors.New("请指定独立的项目子目录")
	}
	for _, s := range []string{"/proc", "/dev", "/sys", "/run", "/usr", "/etc", "/boot", "/root", "/var/lib", "/var/run"} {
		if p == s || strings.HasPrefix(p, s+"/") {
			return errors.New("不支持在系统目录自主运行")
		}
	}
	// A specific user-selected application configuration directory may be a
	// project even when an ancestor has a dot prefix. Reject broad home
	// containers and known credential/private roots, not visibility itself.
	if home != "" {
		for _, rel := range []string{".config", ".cache", ".local", ".local/share", ".local/state"} {
			if p == filepath.Join(home, rel) {
				return errors.New("请选择具体的应用配置子目录")
			}
		}
	}
	for _, part := range strings.Split(p, "/") {
		if !strings.HasPrefix(part, ".") {
			continue
		}
		name := strings.TrimLeft(strings.ToLower(part), ".")
		if privatePart(name) {
			return errors.New("不支持在敏感或凭据目录自主运行")
		}
		switch name {
		case "aws", "azure", "kube", "docker", "codex", "claude", "chatgpt", "mozilla", "git", "gnupg", "ssh", "password-store":
			return errors.New("不支持在敏感或凭据目录自主运行")
		}
	}
	return nil
}

func (a Action) programArgs() ([]string, bool) {
	if a.Tool != "process" || a.Base != "" || a.More || a.Offset != 0 || !isHex(a.File, 16) {
		return nil, false
	}
	if a.Preset == "status" || a.Preset == "cancel" {
		return nil, a.Text == ""
	}
	if a.Preset != "start" || len(a.Text) > 16384 || !utf8.ValidString(a.Text) {
		return nil, false
	}
	var parts []*string
	if json.Unmarshal([]byte(a.Text), &parts) != nil || len(parts) < 1 || len(parts) > 128 {
		return nil, false
	}
	var argv []string
	for _, s := range parts {
		if s == nil || strings.ContainsAny(*s, "\x00�") {
			return nil, false
		}
		argv = append(argv, *s)
	}
	return argv, argv[0] != ""
}

type programResult struct {
	ID        string `json:"id"`
	Digest    string `json:"digest"`
	State     string `json:"state"`
	Exit      int    `json:"exit"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Truncated bool   `json:"truncated"`
}
type program struct {
	id, digest string
	cancel     context.CancelFunc
	done       chan struct{}
	result     programResult
}

func (p *program) active() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}
func (p *program) stop() {
	if p != nil {
		p.cancel()
		<-p.done
	}
}

func (w *Workspace) handleProgram(ctx context.Context, a Action) Outcome {
	argv, ok := a.programArgs()
	if !ok || !w.programs || !w.project || w.external {
		return fail("denied")
	}
	p := w.process
	if a.Preset == "start" && (p == nil || p.id != a.File) {
		if w.busy() || w.used[a.File] {
			return fail("conflict")
		}
		if w.used == nil {
			w.used = map[string]bool{}
		}
		if checkProgramRoot(w.root) != nil {
			return fail("denied")
		}
		w.used[a.File] = true
		run, cancel := context.WithCancel(ctx)
		p = &program{id: a.File, digest: sum(a.Text), cancel: cancel, done: make(chan struct{})}
		w.process = p
		go func() {
			defer close(p.done)
			defer cancel()
			p.result = runInProject(run, w.root, argv, programResult{ID: p.id, Digest: p.digest, State: "failed", Exit: -1})
		}()
	}
	if p == nil || p.id != a.File {
		return fail("not_shared")
	}
	if a.Preset == "start" && p.digest != sum(a.Text) {
		return fail("conflict")
	}
	if a.Preset == "cancel" {
		p.cancel()
	}
	r := programResult{ID: p.id, Digest: p.digest, State: "running", Exit: -1}
	if !p.active() {
		r = p.result
	}
	raw, e := json.Marshal(r)
	if e != nil || len(raw) > Frame {
		return fail("io_error")
	}
	// Keep DEL escaped in the JSON frame so binary logs survive the text relay.
	output := strings.ReplaceAll(string(raw), "\x7f", `\u007f`)
	return Outcome{Code: "ok", Exit: -1, Output: output, Rev: sum(output)}
}
