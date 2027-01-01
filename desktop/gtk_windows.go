package main

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

func showError(s string) {
	title, _ := syscall.UTF16PtrFromString("Shadow Agent")
	msg, _ := syscall.UTF16PtrFromString(s)
	syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(msg)), uintptr(unsafe.Pointer(title)), 16)
}
func loadGTK() ([]uintptr, error) {
	exe, e := os.Executable()
	if e != nil {
		return nil, e
	}
	bin := filepath.Dir(exe)
	// Restrict DLL discovery to the installation and the system directory.
	ok, _, e := syscall.NewLazyDLL("kernel32.dll").NewProc("SetDefaultDllDirectories").Call(0xA00)
	if ok == 0 {
		return nil, e
	}
	var libs []uintptr
	for _, file := range []string{"libgtk-4-1.dll", "libgobject-2.0-0.dll", "libglib-2.0-0.dll", "libgio-2.0-0.dll"} {
		dll, e := syscall.LoadDLL(filepath.Join(bin, file))
		if e != nil {
			return nil, fmt.Errorf("请完整解压压缩包，再从 bin 目录启动。\n%w", e)
		}
		libs = append(libs, uintptr(dll.Handle))
	}
	return libs, nil
}
