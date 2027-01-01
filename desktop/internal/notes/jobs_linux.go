package notes

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func singleLink(st os.FileInfo) bool { v, ok := st.Sys().(*syscall.Stat_t); return ok && v.Nlink == 1 }

type cappedLog struct {
	buf       []byte
	truncated bool
}

func (c *cappedLog) Write(b []byte) (int, error) {
	n := min(len(b), 16384-len(c.buf))
	c.buf = append(c.buf, b[:n]...)
	if n < len(b) {
		c.truncated = true
	}
	return len(b), nil
}
func sandboxArgs(src, dest string) []string { return projectArgs(src, dest, false) }
func projectArgs(src, dest string, live bool) []string {
	mount, dir := "--ro-bind", "/tmp"
	if live {
		mount = "--bind"
		dir = dest
	}
	lib64 := "usr/lib64"
	if _, err := os.Stat("/usr/lib64/ld-linux-x86-64.so.2"); err != nil {
		lib64 = "usr/lib"
	}
	args := []string{"--user", "--map-current-user", "--net", "--", "/usr/bin/bwrap",
		"--unshare-user", "--disable-userns", "--unshare-ipc", "--unshare-uts", "--unshare-pid",
		"--die-with-parent", "--new-session", "--cap-drop", "ALL", "--ro-bind", "/usr", "/usr",
		"--symlink", "usr/bin", "/bin", "--symlink", "usr/lib", "/lib", "--symlink", lib64, "/lib64",
		"--dev", "/dev", "--proc", "/proc", "--size", "1073741824", "--tmpfs", "/tmp",
		"--dir", "/tmp/home", mount, src, dest, "--chdir", dir, "--clearenv", "--setenv", "PATH", "/usr/bin:/bin",
		"--setenv", "HOME", "/tmp/home", "--setenv", "LANG", "C.UTF-8", "--setenv", "LD_LIBRARY_PATH", "/usr/lib/x86_64-linux-gnu/blas:/usr/lib/x86_64-linux-gnu/lapack", "--setenv", "GOPROXY", "off", "--setenv", "GOTOOLCHAIN", "local",
		"--", "/usr/bin/prlimit", "--cpu=240", "--nproc=256", "--nofile=512", "--fsize=268435456", "--core=0", "--"}
	return args
}
func isolated(ctx context.Context, tmp string, recipe []string, r buildReport) buildReport {
	args := append(sandboxArgs(tmp, "/src"),
		"/usr/bin/sh", "-ec", `mkdir -p /tmp/home /tmp/work; cd /tmp/work; cp -R /src/. .; exec "$@"`, "shadow")
	cmd := exec.CommandContext(ctx, "/usr/bin/unshare", append(args, recipe...)...)
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.WaitDelay = time.Second
	var buf cappedLog
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	r.Output = strings.ToValidUTF8(string(buf.buf), "�")
	r.Truncated = buf.truncated
	if err == nil {
		r.State = "passed"
		r.Exit = 0
	} else if ctx.Err() != nil {
		r.State = "stopped"
	} else if cmd.ProcessState != nil {
		r.Exit = cmd.ProcessState.ExitCode()
	} else {
		r.Output = "无法启动隔离构建，请检查 util-linux 与 bubblewrap"
	}
	return r
}

func sameChangeTime(a, b os.FileInfo) bool {
	x, ok := a.Sys().(*syscall.Stat_t)
	y, valid := b.Sys().(*syscall.Stat_t)
	return ok && valid && x.Ctim == y.Ctim
}
