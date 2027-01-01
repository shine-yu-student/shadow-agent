package notes

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

type programLog struct {
	data      []byte
	truncated bool
}

func (w *programLog) Write(p []byte) (int, error) {
	n := min(len(p), 9600-len(w.data))
	w.truncated = w.truncated || n < len(p)
	w.data = append(w.data, p[:n]...)
	return len(p), nil
}

// The host supplies only an already-open directory and a read-only toolchain.
// The child gets its own network, tmp, PID tree and sanitized environment.
func runInProject(ctx context.Context, root *os.Root, argv []string, r programResult) programResult {
	f, e := root.Open(".")
	if e != nil {
		r.Stderr = "无法打开项目目录"
		return r
	}
	defer f.Close()
	args := projectArgs("/proc/self/fd/3", "/work", true)
	cmd := exec.CommandContext(ctx, "/usr/bin/unshare", append(args, argv...)...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.ExtraFiles = []*os.File{f}
	cmd.WaitDelay = 2 * time.Second
	var out, errOut programLog
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	e = cmd.Run()
	r.Stdout = strings.ToValidUTF8(string(out.data), "�")
	r.Stderr = strings.ToValidUTF8(string(errOut.data), "�")
	r.Truncated = out.truncated || errOut.truncated
	if ctx.Err() != nil {
		r.State = "stopped"
		return r
	}
	if cmd.ProcessState != nil {
		r.Exit = cmd.ProcessState.ExitCode()
	}
	if e == nil {
		r.State = "passed"
	} else if r.Stderr == "" {
		r.Stderr = "进程失败，请检查程序和隔离运行环境"
	}
	return r
}
