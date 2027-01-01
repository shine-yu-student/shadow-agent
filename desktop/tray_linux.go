package main

import (
	"context"
	"fmt"
	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/introspect"
	"github.com/godbus/dbus/v5/prop"
	"os"
	"os/exec"
	"time"
)

const (
	notifier  = "org.kde.StatusNotifierItem"
	watcher   = "org.kde.StatusNotifierWatcher"
	menuIface = "com.canonical.dbusmenu"
	itemPath  = dbus.ObjectPath("/StatusNotifierItem")
	menuPath  = dbus.ObjectPath("/Menu")
)

type item struct{ exe string }

func (i *item) Activate(x, y int32) *dbus.Error {
	cmd := exec.Command(i.exe)
	if e := cmd.Start(); e != nil {
		return dbus.MakeFailedError(e)
	}
	go cmd.Wait()
	return nil
}
func (i *item) SecondaryActivate(x, y int32) *dbus.Error           { return i.Activate(x, y) }
func (i *item) ContextMenu(x, y int32) *dbus.Error                 { return i.Activate(x, y) }
func (i *item) Scroll(delta int32, orientation string) *dbus.Error { return nil }

type trayMenu struct {
	item *item
	hub  *Hub
	quit context.CancelFunc
}
type properties = map[string]dbus.Variant
type menuLayout struct {
	ID       int32
	Props    properties
	Children []dbus.Variant
}
type menuProp struct {
	ID    int32
	Props properties
}
type menuClick struct {
	ID        int32
	Event     string
	Data      dbus.Variant
	Timestamp uint32
}

var labels = []string{"", "打开 Shadow Agent", "断开全部连接", "退出 Shadow Agent"}

func menuProperties(id int32) properties {
	if id == 0 {
		return properties{"children-display": dbus.MakeVariant("submenu")}
	}
	if id < 0 || int(id) >= len(labels) {
		return properties{}
	}
	return properties{"label": dbus.MakeVariant(labels[id]), "enabled": dbus.MakeVariant(true), "visible": dbus.MakeVariant(true)}
}
func (m *trayMenu) GetLayout(id, depth int32, names []string) (uint32, menuLayout, *dbus.Error) {
	node := menuLayout{id, menuProperties(id), nil}
	if id == 0 && depth != 0 {
		for i := int32(1); i < int32(len(labels)); i++ {
			node.Children = append(node.Children, dbus.MakeVariant(menuLayout{i, menuProperties(i), nil}))
		}
	}
	return 1, node, nil
}
func (m *trayMenu) GetGroupProperties(ids []int32, names []string) ([]menuProp, *dbus.Error) {
	if len(ids) == 0 {
		ids = []int32{0, 1, 2, 3}
	}
	var out []menuProp
	for _, id := range ids {
		out = append(out, menuProp{id, menuProperties(id)})
	}
	return out, nil
}
func (m *trayMenu) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	v, ok := menuProperties(id)[name]
	if !ok {
		return dbus.MakeVariant(""), nil
	}
	return v, nil
}
func (m *trayMenu) AboutToShow(id int32) (bool, *dbus.Error) { return false, nil }
func (m *trayMenu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return nil, nil, nil
}
func (m *trayMenu) Event(id int32, event string, v dbus.Variant, stamp uint32) *dbus.Error {
	if event != "clicked" {
		return nil
	}
	switch id {
	case 1:
		return m.item.Activate(0, 0)
	case 2:
		m.hub.Stop("*", nil)
	case 3:
		time.AfterFunc(100*time.Millisecond, m.quit)
	}
	return nil
}
func (m *trayMenu) EventGroup(es []menuClick) ([]int32, *dbus.Error) {
	var bad []int32
	for _, e := range es {
		if m.Event(e.ID, e.Event, e.Data, e.Timestamp) != nil {
			bad = append(bad, e.ID)
		}
	}
	return bad, nil
}
func exportItem(bus *dbus.Conn, path dbus.ObjectPath, name string, obj any, data map[string]*prop.Prop) error {
	if e := bus.Export(obj, path, name); e != nil {
		return e
	}
	p, e := prop.Export(bus, path, prop.Map{name: data})
	if e != nil {
		return e
	}
	face := introspect.Interface{Name: name, Methods: introspect.Methods(obj), Properties: p.Introspection(name)}
	node := introspect.Node{Name: string(path), Interfaces: []introspect.Interface{face, prop.IntrospectData}}
	return bus.Export(introspect.NewIntrospectable(&node), path, "org.freedesktop.DBus.Introspectable")
}

type trayImage struct {
	Width, Height int32
	Pixels        []byte
}

func iconImage() []trayImage {
	im := trayImage{32, 32, make([]byte, 32*32*4)}
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			if (x-16)*(x-16)+(y-16)*(y-16) > 240 {
				continue
			}
			c := []byte{255, 85, 66, 144}
			if (x-15)*(x-15)+(y-16)*(y-16) < 106 && (x-20)*(x-20)+(y-12)*(y-12) > 87 || ((x == 22 || y == 10) && x > 18 && x < 26 && y > 6 && y < 14) {
				c = []byte{255, 238, 233, 255}
			}
			copy(im.Pixels[(y*32+x)*4:], c)
		}
	}
	return []trayImage{im}
}
func (h *Hub) trayStatus(v string) { h.mu.Lock(); defer h.mu.Unlock(); h.tray = v }
func runTray(ctx context.Context, h *Hub, quit context.CancelFunc, opts ...dbus.ConnOption) error {
	bus, e := dbus.ConnectSessionBus(opts...)
	if e != nil {
		return e
	}
	defer bus.Close()
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	it := &item{exe}
	menu := &trayMenu{it, h, quit}
	name := fmt.Sprintf("%s-%d-1", notifier, os.Getpid())
	if _, e = bus.RequestName(name, dbus.NameFlagDoNotQueue); e != nil {
		return e
	}
	if e = exportItem(bus, menuPath, menuIface, menu, map[string]*prop.Prop{
		"Version": {Value: uint32(3)}, "TextDirection": {Value: "ltr"}, "Status": {Value: "normal"}, "IconThemePath": {Value: []string{}},
	}); e != nil {
		return e
	}
	if e = exportItem(bus, itemPath, notifier, it, map[string]*prop.Prop{
		"Category": {Value: "ApplicationStatus"}, "Id": {Value: applicationID}, "Title": {Value: "Shadow Agent"},
		"Status": {Value: "Active"}, "IconName": {Value: applicationID}, "IconPixmap": {Value: iconImage()},
		"WindowId": {Value: uint32(0)}, "ItemIsMenu": {Value: false}, "Menu": {Value: menuPath},
	}); e != nil {
		return e
	}
	signals := make(chan *dbus.Signal, 8)
	bus.Signal(signals)
	defer bus.RemoveSignal(signals)
	if e = bus.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, watcher)); e != nil {
		return e
	}
	register := func() bool {
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if bus.Object(watcher, "/StatusNotifierWatcher").CallWithContext(callCtx, watcher+".RegisterStatusNotifierItem", 0, name).Err != nil {
			h.trayStatus("等待托盘宿主")
			return false
		}
		h.trayStatus("托盘已就绪")
		return true
	}
	registered := register()
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-bus.Context().Done():
			return bus.Context().Err()
		case s := <-signals:
			if s == nil {
				return nil
			}
			registered = register()
		case <-timer.C:
			if !registered {
				registered = register()
			}
		}
	}
}
func startTray(ctx context.Context, h *Hub, quit context.CancelFunc) {
	for ctx.Err() == nil {
		_ = runTray(ctx, h, quit)
		h.trayStatus("未找到桌面会话总线")
		select {
		case <-ctx.Done():
			return
		case <-time.After(6 * time.Second):
		}
	}
}
