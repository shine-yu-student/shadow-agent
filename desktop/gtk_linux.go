package main

import (
	"fmt"
	"github.com/ebitengine/purego"
	"os"
)

func showError(s string) { fmt.Fprintln(os.Stderr, s) }
func loadGTK() ([]uintptr, error) {
	lib, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil, fmt.Errorf("GTK 4 加载失败。Arch Linux 请运行 sudo pacman -S --needed gtk4\n%w", err)
	}
	return []uintptr{lib, lib, lib, lib}, nil
}
