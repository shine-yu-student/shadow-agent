package main

import (
	"errors"
	"net"
	"net/rpc"
	"os"
)

func owned(os.FileInfo) bool { return true }
func backend() error         { return errors.New("独立后台需要 Linux") }
func serviceStatus() error   { return backend() }

// Retain the in-process desktop path on Windows.
func frontend() (*rpc.Client, *os.File, error) {
	p, e := locations()
	if e != nil {
		return nil, nil, e
	}
	h, e := newHub(p)
	if e != nil {
		return nil, nil, e
	}
	a, b := net.Pipe()
	srv := rpc.NewServer()
	if e = srv.RegisterName("Hub", h); e != nil {
		return nil, nil, e
	}
	go func() { srv.ServeConn(a); h.shutdown() }()
	return rpc.NewClient(b), nil, nil
}
