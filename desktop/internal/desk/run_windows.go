package desk

import (
	"os/exec"
	"syscall"
)

const nonblock = 0

func setProcess(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
