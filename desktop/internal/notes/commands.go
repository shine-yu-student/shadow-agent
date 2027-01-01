package notes

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Only built-in text filters may run. No executable, path or argument vector
// can be obtained from the peer.
func preset(parent context.Context, kind string, in io.Reader, out io.Writer) error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	switch kind {
	case "version":
		cmd = exec.CommandContext(ctx, exe, "--version")
	case "stats":
		cmd = exec.CommandContext(ctx, exe, "--text-stats")
	case "sort":
		cmd = exec.CommandContext(ctx, exe, "--sort-lines")
	default:
		return errors.New("未知文本操作")
	}
	cmd.Env = []string{}
	cmd.Stdin = in
	cmd.Stdout = out
	cmd.WaitDelay = time.Second
	return cmd.Run()
}

type statistics struct {
	Bytes int64 `json:"bytes"`
	Runes int64 `json:"characters"`
	Words int64 `json:"words"`
	Lines int64 `json:"lines"`
}

func Filter(flag string, in io.Reader, out io.Writer) error {
	switch flag {
	case "--text-stats":
		var s statistics
		var inWord, endLine bool
		r := bufio.NewReaderSize(in, Frame+1)
		for {
			chunk, more, e := next(r)
			if e != nil {
				return e
			}
			s.Bytes += int64(len(chunk))
			s.Runes += int64(utf8.RuneCountInString(chunk))
			for _, ch := range chunk {
				word := !unicode.IsSpace(ch)
				if word && !inWord {
					s.Words++
				}
				inWord = word
				endLine = ch == '\n'
				if endLine {
					s.Lines++
				}
			}
			if !more {
				break
			}
		}
		if s.Bytes > 0 && !endLine {
			s.Lines++
		}
		return json.NewEncoder(out).Encode(s)
	case "--sort-lines":
		// Sorting requires the full set of lines and is isolated in this process.
		var lines []string
		r := bufio.NewReader(in)
		var trailing bool
		for {
			line, e := r.ReadString('\n')
			if e != nil && !errors.Is(e, io.EOF) {
				return e
			}
			if len(line) > 0 {
				if !TextOK(line) {
					return errors.New("只支持普通 UTF-8 文本")
				}
				trailing = strings.HasSuffix(line, "\n")
				if trailing {
					line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
				}
				lines = append(lines, line)
			}
			if e == io.EOF {
				break
			}
		}
		sort.Strings(lines)
		w := bufio.NewWriter(out)
		for i, line := range lines {
			if _, e := w.WriteString(line); e != nil {
				return e
			}
			if trailing || i < len(lines)-1 {
				if e := w.WriteByte('\n'); e != nil {
					return e
				}
			}
		}
		return w.Flush()
	}
	return errors.New("未知文本操作")
}
