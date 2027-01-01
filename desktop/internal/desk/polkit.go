package desk

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Only the GTK command page calls this function. The remote protocol has
// no command-line field, administrator mode or access to this result.
func LocalPolkit(args []string) ([]string, error) {
	return localPolkit(args, os.Stat)
}
func localPolkit(args []string, stat func(string) (os.FileInfo, error)) ([]string, error) {
	if runtime.GOOS != "linux" || len(args) == 0 || !filepath.IsAbs(args[0]) {
		return nil, errors.New("请填写本机系统程序的绝对路径，例如 /usr/bin/id")
	}
	program, e := filepath.EvalSymlinks(args[0])
	if e != nil || !strings.HasPrefix(program, "/usr/bin/") || filepath.Dir(program) != "/usr/bin" {
		return nil, errors.New("请选择 /usr/bin 内已安装的系统程序")
	}
	st, e := os.Stat(program)
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0111 == 0 || st.Mode().Perm()&0022 != 0 {
		return nil, errors.New("系统程序不可执行或可由组或其他用户改写")
	}
	if _, err := stat("/usr/bin/pkexec"); err != nil {
		return nil, errors.New("未找到 /usr/bin/pkexec，请安装 polkit 并启动 hyprpolkitagent")
	}
	return append([]string{"/usr/bin/pkexec", "--disable-internal-agent", program}, args[1:]...), nil
}
