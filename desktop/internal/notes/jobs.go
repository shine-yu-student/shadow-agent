package notes

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type buildReport struct {
	Task      string `json:"task"`
	State     string `json:"state"`
	Exit      int    `json:"exit"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}
type buildTask struct {
	kind   string
	cancel context.CancelFunc
	done   chan struct{}
	result buildReport
}

func jobPreset(kind string) bool { return kind == "build" || kind == "test" || kind == "job" }
func (w *Workspace) busy() bool {
	if w.process.active() {
		return true
	}
	if w.task == nil {
		return false
	}
	select {
	case <-w.task.done:
		return false
	default:
		return true
	}
}
func (w *Workspace) stopTask() {
	w.process.stop()
	if w.task != nil {
		w.task.cancel()
		<-w.task.done
	}
}
func (w *Workspace) handleJob(ctx context.Context, kind string) Outcome {
	if kind != "job" {
		if w.busy() {
			return fail("conflict")
		}
		run, cancel := context.WithTimeout(ctx, 5*time.Minute)
		task := &buildTask{kind: kind, cancel: cancel, done: make(chan struct{})}
		w.task = task
		go func() {
			defer close(task.done)
			defer cancel()
			task.result = w.runJob(run, kind)
		}()
	}
	if w.task == nil {
		return fail("not_shared")
	}
	report := buildReport{Task: w.task.kind, State: "running", Exit: -1}
	select {
	case <-w.task.done:
		report = w.task.result
	default:
	}
	raw, _ := json.Marshal(report)
	return Outcome{Code: "ok", Output: string(raw), Rev: sum(string(raw)), Exit: 0}
}
func (w *Workspace) runJob(ctx context.Context, kind string) buildReport {
	r := buildReport{Task: kind, State: "failed", Exit: -1}
	tmp, e := os.MkdirTemp("", "shadow-build-")
	if e != nil {
		r.Output = "无法创建临时构建目录"
		return r
	}
	defer os.RemoveAll(tmp)
	for name, rev := range w.docs {
		r.Output = "快照失败，请核对本机文件 " + name
		if ctx.Err() != nil || w.parents(name, false) != nil {
			return r
		}
		dst := filepath.Join(tmp, name)
		if os.MkdirAll(filepath.Dir(dst), 0700) != nil {
			return r
		}
		st, e := w.root.Lstat(name)
		if e != nil || !singleLink(st) {
			return r
		}
		out, e := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600|st.Mode().Perm()&0100)
		if e != nil {
			return r
		}
		got, _, e := copyChecked(ctx, w.root, name, out)
		if out.Close() != nil || e != nil || got != rev {
			return r
		}
	}
	args := recipe(w.docs, kind)
	if len(args) == 0 {
		r.Output = "未找到支持的项目入口，请查看项目说明"
		return r
	}
	return isolated(ctx, tmp, args, r)
}
func recipe(files map[string]string, kind string) []string {
	test := kind == "test"
	has := func(name string) bool { _, ok := files[name]; return ok }
	switch {
	case has("Makefile") || has("makefile") || has("GNUmakefile"):
		if test {
			return []string{"make", "test"}
		}
		return []string{"make", "-j2"}
	case has("CMakeLists.txt"):
		if test {
			return []string{"sh", "-ec", "cmake -S . -B build && cmake --build build -j2 && ctest --test-dir build --output-on-failure"}
		}
		return []string{"sh", "-ec", "cmake -S . -B build && cmake --build build -j2"}
	case has("go.mod"):
		return []string{"go", kind, "./..."}
	case has("Cargo.toml"):
		return []string{"cargo", kind, "--offline"}
	case has("package.json"):
		return []string{"npm", "--offline", "run", kind}
	case has("main.cpp") && !test:
		return []string{"g++", "-O2", "-std=c++20", "main.cpp", "-o", "main"}
	case has("main.c") && !test:
		return []string{"gcc", "-O2", "main.c", "-o", "main"}
	}
	for name := range files {
		if strings.HasSuffix(name, ".py") {
			if !test {
				return []string{"python3", "-m", "compileall", "-q", "."}
			}
			for p := range files {
				if strings.HasPrefix(p, "tests/") {
					return []string{"python3", "-m", "unittest", "discover", "-s", "tests", "-v"}
				}
			}
			return []string{"python3", "-m", "unittest", "discover", "-v"}
		}
	}
	return nil
}
