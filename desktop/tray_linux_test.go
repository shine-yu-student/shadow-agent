package main

import (
	"context"
	"fmt"
	"github.com/godbus/dbus/v5"
	"os"

	"testing"
	"time"
)

type testWatcher struct{ names chan string }

func (w *testWatcher) RegisterStatusNotifierItem(name string) *dbus.Error {
	w.names <- name
	return nil
}

func TestDesktopTray(t *testing.T) {
	if os.Getenv("SHADOW_TRAY_TEST") != "1" {
		t.Skip("use an isolated dbus-run-session")
	}
	var opts []dbus.ConnOption
	if os.Getenv("SHADOW_MOCK_BUS") == "1" {
		opts = append(opts, dbus.WithAuth(dbus.AuthAnonymous()))
	}
	bus, err := dbus.ConnectSessionBus(opts...)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()
	w := &testWatcher{make(chan string, 4)}
	if err = bus.Export(w, "/StatusNotifierWatcher", watcher); err != nil {
		t.Fatal(err)
	}
	own := func() {
		if k, e := bus.RequestName(watcher, dbus.NameFlagDoNotQueue); e != nil || k != dbus.RequestNameReplyPrimaryOwner {
			t.Fatal(k, e)
		}
	}
	own()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := &Hub{}
	ended := make(chan error, 1)
	go func() { ended <- runTray(ctx, h, cancel, opts...) }()
	registered := func() string {
		select {
		case name := <-w.names:
			return name
		case e := <-ended:
			t.Fatal(e)
		case <-time.After(4 * time.Second):
			t.Fatal("no registration")
		}
		return ""
	}
	name := registered()
	if name != fmt.Sprintf("%s-%d-1", notifier, os.Getpid()) {
		t.Fatal(name)
	}
	if _, e := bus.ReleaseName(watcher); e != nil {
		t.Fatal(e)
	}
	own()
	registered()
	item := bus.Object(name, itemPath)
	if value, e := item.GetProperty(notifier + ".Menu"); e != nil || value.Value() != menuPath {
		t.Fatal(value, e)
	}
	menu := bus.Object(name, menuPath)
	result := menu.Call(menuIface+".GetLayout", 0, int32(0), int32(-1), []string{})
	if result.Err != nil {
		t.Fatal(result.Err)
	}
	if s := dbus.SignatureOf(uint32(1), menuLayout{}).String(); s != "u(ia{sv}av)" {
		t.Fatal(s)
	}
	var rev uint32
	var layout menuLayout
	if e := result.Store(&rev, &layout); e != nil || rev != 1 || len(layout.Children) != 3 {
		t.Fatal(layout, e)
	}
	if err = menu.Call(menuIface+".Event", 0, int32(3), "clicked", dbus.MakeVariant(int32(0)), uint32(0)).Err; err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-ended:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("tray did not exit")
	}
}
