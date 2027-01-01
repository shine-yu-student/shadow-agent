package desk

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
	"unicode"
)

const MaxOutput = 128 << 10

type Result struct {
	Text      string
	Err       error
	Truncated bool
	Code      int
}
type capture struct {
	data      bytes.Buffer
	truncated bool
}

func (w *capture) Write(b []byte) (int, error) {
	n := len(b)
	if left := MaxOutput - w.data.Len(); n > left {
		b = b[:left]
		w.truncated = true
	}
	w.data.Write(b)
	return n, nil
}

// Parse handles literal single/double quoted arguments. Never performs shell
// expansion or backslash processing, so Windows paths retain all separators.
func Parse(s string) ([]string, error) {
	if strings.ContainsAny(s, "\x00\r\n") {
		return nil, errors.New("请输入单行命令")
	}
	var args []string
	var b strings.Builder
	var quote rune
	word := false
	flush := func() {
		if word {
			args = append(args, b.String())
			word = false
			b.Reset()
		}
	}
	for _, r := range s {
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				b.WriteRune(r)
			}
		} else if r == '\'' || r == '"' {
			quote = r
			word = true
		} else if unicode.IsSpace(r) {
			flush()
		} else {
			b.WriteRune(r)
			word = true
		}
	}
	flush()
	if quote != 0 {
		return nil, errors.New("请补全闭合引号")
	}
	if len(args) == 0 || args[0] == "" {
		return nil, errors.New("请输入要运行的程序名")
	}
	return args, nil
}
func Run(parent context.Context, dir string, args []string) Result {
	if len(args) == 0 {
		return Result{Err: errors.New("没有程序名"), Code: -1}
	}
	ctx, stop := context.WithTimeout(parent, 30*time.Second)
	defer stop()
	command := exec.CommandContext(ctx, args[0], args[1:]...)
	command.Dir = dir
	command.WaitDelay = 1200 * time.Millisecond
	setProcess(command)
	var capped capture
	command.Stdout = &capped
	command.Stderr = &capped
	err := command.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	code := -1
	if command.ProcessState != nil {
		code = command.ProcessState.ExitCode()
	}
	text := strings.ToValidUTF8(capped.data.String(), "�")
	return Result{Text: strings.ReplaceAll(text, "\x00", "␀"), Err: err, Truncated: capped.truncated, Code: code}
}
