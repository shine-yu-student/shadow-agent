package main

import (
	"context"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"shadow.local/agent/internal/desk"
	"shadow.local/agent/internal/diagnostic"
	"shadow.local/agent/internal/notes"
)

//go:embed licenses/MITA-1.0.txt
var licenseText string

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--license" {
		fmt.Print(licenseText)
		return
	}
	runtime.LockOSThread()
	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "--backend" || args[0] == "--status") {
		command := backend
		if args[0] == "--status" {
			command = serviceStatus
		}
		if err := command(); err != nil {
			fail(err)
		}
		return
	}
	if len(args) == 1 && (args[0] == "--text-stats" || args[0] == "--sort-lines") {
		if e := notes.Filter(args[0], os.Stdin, os.Stdout); e != nil {
			fail(e)
		}
		return
	}
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println(desk.Version)
		return
	}
	if len(args) > 0 && args[0] == "--self-test" && len(args) <= 2 {
		path := "."
		if len(args) == 2 {
			path = args[1]
		}
		dir, e := filepath.Abs(path)
		if e != nil {
			fail(e)
		}
		root, e := os.OpenRoot(dir)
		if e != nil {
			fail(e)
		}
		_, e = desk.Measure(context.Background(), root, func(i int, r diagnostic.Receipt) {
			label := [4]string{"写入临时文件", "读回并核对", "运行版本命令", "清理临时目录"}[i]
			state := "通过"
			if r.State[i] < 0 {
				state = "失败"
			}
			fmt.Printf("%s    %s    %d ms\n", label, state, r.MS[i])
		})
		root.Close()
		if e != nil {
			fail(e)
		}
		fmt.Println("自检通过    临时目录已清理")
		return
	}
	if len(args) == 1 && args[0] == "--help" {
		fmt.Println("shadow-agent [DIRECTORY ...] [--external DIRECTORY ...]\nshadow-agent --status\nshadow-agent --self-test [DIRECTORY]\nshadow-agent --version | --license\nshadow-agent --text-stats | --sort-lines (stdin)")
		return
	}
	if err := startGUI(args); err != nil {
		showError(err.Error())
		os.Exit(1)
	}
}
func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
