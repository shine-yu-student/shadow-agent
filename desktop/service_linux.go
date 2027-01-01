package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/rpc"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func owned(info os.FileInfo) bool {
	s, ok := info.Sys().(*syscall.Stat_t)
	return ok && s.Uid == uint32(os.Getuid())
}
func (p paths) socket() string { return filepath.Join(p.Run, "control.sock") }
func lockFile(p paths, kind string) (*os.File, error) {
	f, e := os.OpenFile(filepath.Join(p.Run, kind+".lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func sameUser(c *net.UnixConn) bool {
	raw, e := c.SyscallConn()
	if e != nil {
		return false
	}
	good := false
	e = raw.Control(func(fd uintptr) {
		v, err := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		good = err == nil && int(v.Uid) == os.Getuid()
	})
	return e == nil && good
}
func connectHub(p paths) (*rpc.Client, error) {
	c, e := net.DialUnix("unix", nil, &net.UnixAddr{Name: p.socket(), Net: "unix"})
	if e != nil {
		return nil, e
	}
	if !sameUser(c) {
		c.Close()
		return nil, errors.New("后台用户不匹配")
	}
	return rpc.NewClient(c), nil
}
func startService(p paths) (*rpc.Client, error) {
	if r, e := connectHub(p); e == nil {
		return r, nil
	}
	exe, e := os.Executable()
	if e != nil {
		return nil, e
	}
	cmd := exec.Command(exe, "--backend")
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	log, e := os.OpenFile(filepath.Join(p.Run, "startup.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	defer log.Close()
	cmd.Stderr = log
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	go cmd.Wait()
	for range 80 {
		time.Sleep(50 * time.Millisecond)
		if r, e := connectHub(p); e == nil {
			return r, nil
		}
	}
	return nil, fmt.Errorf("后台未能启动，请查看 %s", log.Name())
}
func backend() error {
	p, e := locations()
	if e != nil {
		return e
	}
	lock, e := lockFile(p, "service")
	if errors.Is(e, syscall.EWOULDBLOCK) {
		return nil
	}
	if e != nil {
		return e
	}
	defer lock.Close()
	h, e := newHub(p)
	if e != nil {
		return e
	}
	rpcServer := rpc.NewServer()
	if e = rpcServer.RegisterName("Hub", h); e != nil {
		return e
	}
	if st, e := os.Lstat(p.socket()); e == nil {
		if !owned(st) || st.Mode()&os.ModeSocket == 0 {
			return errors.New("控制套接字被占用")
		}
		if e = os.Remove(p.socket()); e != nil {
			return e
		}
	}
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: p.socket(), Net: "unix"})
	if e != nil {
		return e
	}
	defer listener.Close()
	if e = os.Chmod(p.socket(), 0600); e != nil {
		return e
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer cancel()
	go startTray(ctx, h, cancel)
	go func() { <-ctx.Done(); listener.Close() }()
	defer h.shutdown()
	for {
		c, e := listener.AcceptUnix()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			return e
		}
		if !sameUser(c) {
			c.Close()
			continue
		}
		go rpcServer.ServeConn(c)
	}
}
func frontend() (r *rpc.Client, lock *os.File, err error) {
	p, e := locations()
	if e != nil {
		return nil, nil, e
	}
	c, e := startService(p)
	if e != nil {
		return nil, nil, e
	}
	l, e := lockFile(p, "window")
	if e != nil {
		defer c.Close()
		if errors.Is(e, syscall.EWOULDBLOCK) {
			var ignored int
			return nil, nil, c.Call("Hub.Focus", 0, &ignored)
		}
		return nil, nil, e
	}
	return c, l, nil
}
func serviceStatus() error {
	p, e := locations()
	if e != nil {
		return e
	}
	c, e := connectHub(p)
	if e != nil {
		return e
	}
	defer c.Close()
	var v View
	if e = c.Call("Hub.View", "", &v); e != nil {
		return e
	}
	n := 0
	for _, s := range v.States {
		if s.Live {
			n++
		}
	}
	fmt.Printf("%s · 后台在线 · %s · %d 个活动连接\n", v.Version, v.Tray, n)
	return nil
}
