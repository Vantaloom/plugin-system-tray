//go:build linux

package main

import (
	"bytes"
	"context"
	"fmt"
	"image/png"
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
	go s.ctrl.choose("open")
	return nil
}

func (s *sniItem) SecondaryActivate(x, y int32) *dbus.Error {
	go s.ctrl.choose("folder")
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
		go m.ctrl.choose("open")
	case 2:
		go m.ctrl.choose("folder")
	case 4:
		go m.ctrl.choose("restart")
	case 5:
		go m.ctrl.choose("quit")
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

// SNI expects ARGB in network byte order. Average premultiplied samples so
// that transparent rounded corners stay clean on both light and dark panels.
func trayPixmaps() ([]sniPixmap, error) {
	src, err := png.Decode(bytes.NewReader(trayPNG))
	if err != nil {
		return nil, err
	}
	bounds := src.Bounds()
	var out []sniPixmap
	for _, size := range []int{16, 22, 24, 32, 48, 64} {
		data := make([]byte, 0, size*size*4)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				var a, r, g, b, n uint64
				for sy := y * bounds.Dy() / size; sy < (y+1)*bounds.Dy()/size; sy++ {
					for sx := x * bounds.Dx() / size; sx < (x+1)*bounds.Dx()/size; sx++ {
						red, green, blue, alpha := src.At(sx, sy).RGBA()
						a += uint64(alpha)
						r += uint64(red)
						g += uint64(green)
						b += uint64(blue)
						n++
					}
				}
				if a == 0 {
					data = append(data, 0, 0, 0, 0)
					continue
				}
				data = append(data, byte(a/n>>8), byte(255*r/a), byte(255*g/a), byte(255*b/a))
			}
		}
		out = append(out, sniPixmap{Width: int32(size), Height: int32(size), Data: data})
	}
	return out, nil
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

	pix, err := trayPixmaps()
	if err != nil {
		_ = conn.Close()
		ctrl.status.set("linux-sni-dbus", false, busName, "decode app icon: "+err.Error())
		return func() {}
	}
	_, _ = prop.Export(conn, dbus.ObjectPath("/StatusNotifierItem"), prop.Map{
		"org.kde.StatusNotifierItem": {
			"Category":   {Value: "ApplicationStatus", Writable: false, Emit: prop.EmitTrue},
			"Id":         {Value: "vantaloom", Writable: false, Emit: prop.EmitTrue},
			"Title":      {Value: "Vantaloom", Writable: false, Emit: prop.EmitTrue},
			"Status":     {Value: "Active", Writable: false, Emit: prop.EmitTrue},
			"IconName":   {Value: "", Writable: false, Emit: prop.EmitTrue},
			"IconPixmap": {Value: pix, Writable: false, Emit: prop.EmitTrue},
			"ToolTip":    {Value: sniToolTip{Pixmaps: pix, Title: "Vantaloom", SubTitle: "本地工作台正在运行"}, Writable: false, Emit: prop.EmitTrue},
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
