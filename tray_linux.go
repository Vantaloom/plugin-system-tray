//go:build linux

package main

import (
	"context"
	"fmt"
	"os"

	"github.com/godbus/dbus/v5"
	"github.com/godbus/dbus/v5/prop"
)

type sniPixmap struct {
	Width  int32
	Height int32
	Data   []byte
}

type sniToolTip struct {
	IconName string
	Pixmaps  []sniPixmap
	Title    string
	SubTitle string
}

type sniItem struct {
	ctrl *trayController
}

func (s *sniItem) Activate(x, y int32) *dbus.Error {
	go s.ctrl.handleAction("open")
	return nil
}

func (s *sniItem) SecondaryActivate(x, y int32) *dbus.Error {
	go s.ctrl.handleAction("folder")
	return nil
}

func (s *sniItem) ContextMenu(x, y int32) *dbus.Error {
	return nil
}

func (s *sniItem) Scroll(delta int32, orientation string) *dbus.Error {
	return nil
}

type dbusMenuLayout struct {
	ID       int32
	Props    map[string]dbus.Variant
	Children []dbus.Variant
}

type dbusMenuItemProps struct {
	ID    int32
	Props map[string]dbus.Variant
}

type dbusMenu struct {
	ctrl *trayController
}

func (m *dbusMenu) GetLayout(parentID int32, recursionDepth int32, propertyNames []string) (uint32, dbusMenuLayout, *dbus.Error) {
	mkItem := func(id int32, label string, sep bool) dbus.Variant {
		p := map[string]dbus.Variant{
			"enabled": dbus.MakeVariant(true),
			"visible": dbus.MakeVariant(true),
		}
		if sep {
			p["type"] = dbus.MakeVariant("separator")
		} else {
			p["label"] = dbus.MakeVariant(label)
		}
		return dbus.MakeVariant(dbusMenuLayout{
			ID:       id,
			Props:    p,
			Children: []dbus.Variant{},
		})
	}
	root := dbusMenuLayout{
		ID: 0,
		Props: map[string]dbus.Variant{
			"children-display": dbus.MakeVariant("submenu"),
		},
		Children: []dbus.Variant{
			mkItem(1, "打开 Vantaloom 工作台", false),
			mkItem(2, "打开便携存储目录", false),
			mkItem(3, "", true),
			mkItem(4, "重启后台服务", false),
			mkItem(5, "退出 Vantaloom", false),
		},
	}
	return 1, root, nil
}

func (m *dbusMenu) GetGroupProperties(ids []int32, propertyNames []string) ([]dbusMenuItemProps, *dbus.Error) {
	return []dbusMenuItemProps{}, nil
}

func (m *dbusMenu) GetProperty(id int32, name string) (dbus.Variant, *dbus.Error) {
	return dbus.MakeVariant(""), nil
}

func (m *dbusMenu) Event(id int32, eventID string, data dbus.Variant, timestamp uint32) *dbus.Error {
	if eventID != "clicked" {
		return nil
	}
	switch id {
	case 1:
		go m.ctrl.handleAction("open")
	case 2:
		go m.ctrl.handleAction("folder")
	case 4:
		go m.ctrl.handleAction("restart")
	case 5:
		go m.ctrl.handleAction("quit")
	}
	return nil
}

func (m *dbusMenu) EventGroup(events []struct {
	ID        int32
	EventID   string
	Data      dbus.Variant
	Timestamp uint32
}) ([]int32, *dbus.Error) {
	for _, ev := range events {
		_ = m.Event(ev.ID, ev.EventID, ev.Data, ev.Timestamp)
	}
	return []int32{}, nil
}

func (m *dbusMenu) AboutToShow(id int32) (bool, *dbus.Error) {
	return false, nil
}

func (m *dbusMenu) AboutToShowGroup(ids []int32) ([]int32, []int32, *dbus.Error) {
	return []int32{}, []int32{}, nil
}

func buildBrandPixmap24() []sniPixmap {
	const sz = 24
	buf := make([]byte, sz*sz*4) // ARGB32 network byte order
	for y := 0; y < sz; y++ {
		for x := 0; x < sz; x++ {
			off := (y*sz + x) * 4
			if x >= 3 && x < sz-3 && y >= 3 && y < sz-3 {
				buf[off+0] = 0xFF // A
				buf[off+1] = 0x10 // R
				buf[off+2] = 0xB9 // G (emerald/teal brand accent)
				buf[off+3] = 0x81 // B
			}
		}
	}
	return []sniPixmap{{Width: sz, Height: sz, Data: buf}}
}

func startPlatformTray(ctx context.Context, ctrl *trayController) func() {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		ctrl.status.set("linux-sni-dbus", false, "", "session bus unavailable: "+err.Error())
		return func() {}
	}

	busName := fmt.Sprintf("org.kde.StatusNotifierItem-%d-1", os.Getpid())
	reply, err := conn.RequestName(busName, dbus.NameFlagDoNotQueue)
	if err != nil || reply != dbus.RequestNameReplyPrimaryOwner {
		_ = conn.Close()
		ctrl.status.set("linux-sni-dbus", false, busName, fmt.Sprintf("request name %s failed: %v", busName, err))
		return func() {}
	}

	item := &sniItem{ctrl: ctrl}
	menu := &dbusMenu{ctrl: ctrl}
	_ = conn.Export(item, dbus.ObjectPath("/StatusNotifierItem"), "org.kde.StatusNotifierItem")
	_ = conn.Export(menu, dbus.ObjectPath("/MenuBar"), "com.canonical.dbusmenu")

	pix := buildBrandPixmap24()
	_, _ = prop.Export(conn, dbus.ObjectPath("/StatusNotifierItem"), prop.Map{
		"org.kde.StatusNotifierItem": {
			"Category":   {Value: "ApplicationStatus", Writable: false, Emit: prop.EmitTrue},
			"Id":         {Value: "vantaloom", Writable: false, Emit: prop.EmitTrue},
			"Title":      {Value: "Vantaloom", Writable: false, Emit: prop.EmitTrue},
			"Status":     {Value: "Active", Writable: false, Emit: prop.EmitTrue},
			"IconName":   {Value: "", Writable: false, Emit: prop.EmitTrue},
			"IconPixmap": {Value: pix, Writable: false, Emit: prop.EmitTrue},
			"ToolTip":    {Value: sniToolTip{Title: "Vantaloom 1.0", SubTitle: "本地工作台正在运行"}, Writable: false, Emit: prop.EmitTrue},
			"ItemIsMenu": {Value: false, Writable: false, Emit: prop.EmitTrue},
			"Menu":       {Value: dbus.ObjectPath("/MenuBar"), Writable: false, Emit: prop.EmitTrue},
		},
	})

	registerWithWatcher := func() {
		obj := conn.Object("org.kde.StatusNotifierWatcher", "/StatusNotifierWatcher")
		call := obj.Call("org.kde.StatusNotifierWatcher.RegisterStatusNotifierItem", 0, busName)
		if call.Err != nil {
			ctrl.status.set("linux-sni-dbus", true, busName, "exported /StatusNotifierItem & /MenuBar (watcher pending: "+call.Err.Error()+")")
		} else {
			ctrl.status.set("linux-sni-dbus", true, busName, "registered with org.kde.StatusNotifierWatcher")
		}
	}
	registerWithWatcher()

	_ = conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.DBus"),
		dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, "org.kde.StatusNotifierWatcher"),
	)
	sigCh := make(chan *dbus.Signal, 8)
	conn.Signal(sigCh)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-sigCh:
				if !ok {
					return
				}
				if len(sig.Body) >= 3 {
					if newOwner, _ := sig.Body[2].(string); newOwner != "" {
						registerWithWatcher()
					}
				}
			}
		}
	}()

	return func() {
		conn.RemoveSignal(sigCh)
		_ = conn.Close()
	}
}
