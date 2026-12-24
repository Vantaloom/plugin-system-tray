//go:build windows

package main

import (
	"context"
	"runtime"
	"syscall"
	"unsafe"
)

const (
	wmUser         = 0x0400
	wmTrayCallback = wmUser + 42
	wmCommand      = 0x0111
	wmClose        = 0x0010
	wmDestroy      = 0x0002
	wmLButtonUp    = 0x0202
	wmLButtonDbl   = 0x0203
	wmRButtonUp    = 0x0205
	wmContextMenu  = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmReturnCmd   = 0x0100
	tpmNonotify    = 0x0080

	appIconResource = 1 // tools/windows-resources stamps this group before signing.

	cmdOpenWorkbench = 1001
	cmdOpenFolder    = 1002
	cmdRestart       = 1003
	cmdQuit          = 1004
)

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	shell32                      = syscall.NewLazyDLL("shell32.dll")
	kernel32                     = syscall.NewLazyDLL("kernel32.dll")
	procGetModuleHandleW         = kernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW         = user32.NewProc("RegisterClassExW")
	procCreateWindowExW          = user32.NewProc("CreateWindowExW")
	procDefWindowProcW           = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procGetMessageW              = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessageW         = user32.NewProc("DispatchMessageW")
	procPostMessageW             = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procLoadImageW               = user32.NewProc("LoadImageW")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon              = user32.NewProc("DestroyIcon")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenuW              = user32.NewProc("AppendMenuW")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procSetForegroundWnd         = user32.NewProc("SetForegroundWindow")
	procShellNotifyIconW         = shell32.NewProc("Shell_NotifyIconW")
)

type wndClassExW struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   syscall.Handle
	Icon       syscall.Handle
	Cursor     syscall.Handle
	Background syscall.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     syscall.Handle
}

type point struct {
	X, Y int32
}

type winMsg struct {
	Hwnd    syscall.Handle
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             syscall.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            syscall.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     syscall.Handle
}

func loadTrayIcon(module uintptr) (uintptr, error) {
	const (
		imageIcon  = 1
		smCxSmIcon = 49
		smCySmIcon = 50
	)
	width, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	height, _, _ := procGetSystemMetrics.Call(smCySmIcon)
	if module != 0 {
		icon, _, _ := procLoadImageW.Call(module, appIconResource, imageIcon, width, height, 0)
		if icon != 0 {
			return icon, nil
		}
	}
	// A plain go build has no PE resources. Decode the identical packaged PNG.
	icon, _, err := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&trayPNG[0])), uintptr(len(trayPNG)), 1, 0x00030000, width, height, 0)
	if icon == 0 {
		return 0, err
	}
	return icon, nil
}

func startPlatformTray(ctx context.Context, ctrl *trayController) func() {
	hwndCh := make(chan syscall.Handle, 1)
	doneCh := make(chan struct{})

	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(doneCh)

		hInst, _, _ := procGetModuleHandleW.Call(0)
		clsName, _ := syscall.UTF16PtrFromString("VantaloomSystemTrayHiddenWnd")

		wndProc := syscall.NewCallback(func(hwnd syscall.Handle, msg uint32, wParam, lParam uintptr) uintptr {
			switch msg {
			case wmTrayCallback:
				ev := uint32(lParam & 0xFFFF)
				switch ev {
				case wmLButtonUp, wmLButtonDbl:
					go ctrl.choose("open")
				case wmRButtonUp, wmContextMenu:
					showWin32PopupMenu(hwnd, ctrl)
				}
				return 0
			case wmClose:
				_, _, _ = procDestroyWindow.Call(uintptr(hwnd))
				return 0
			case wmDestroy:
				_, _, _ = procPostQuitMessage.Call(0)
				return 0
			}
			ret, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
			return ret
		})

		wcx := wndClassExW{
			Size:      uint32(unsafe.Sizeof(wndClassExW{})),
			WndProc:   wndProc,
			Instance:  syscall.Handle(hInst),
			ClassName: clsName,
		}
		_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wcx)))

		wTitle, _ := syscall.UTF16PtrFromString("Vantaloom Tray")
		// HWND_MESSAGE = ^uintptr(2) (-3)
		hwndRaw, _, err := procCreateWindowExW.Call(
			0,
			uintptr(unsafe.Pointer(clsName)),
			uintptr(unsafe.Pointer(wTitle)),
			0, 0, 0, 0, 0,
			^uintptr(2),
			0,
			hInst,
			0,
		)
		if hwndRaw == 0 {
			ctrl.status.set("win32-shell-notify", false, "", err.Error())
			hwndCh <- 0
			return
		}
		hwnd := syscall.Handle(hwndRaw)

		hIcon, iconErr := loadTrayIcon(hInst)
		if iconErr != nil {
			ctrl.status.set("win32-shell-notify", false, "", "load app icon: "+iconErr.Error())
			_, _, _ = procDestroyWindow.Call(hwndRaw)
			hwndCh <- 0
			return
		}
		defer procDestroyIcon.Call(hIcon)
		var nid notifyIconDataW
		nid.CbSize = uint32(unsafe.Sizeof(nid))
		nid.HWnd = hwnd
		nid.UID = 1
		nid.UFlags = nifMessage | nifIcon | nifTip
		nid.UCallbackMessage = wmTrayCallback
		nid.HIcon = syscall.Handle(hIcon)
		tip, _ := syscall.UTF16FromString("Vantaloom")
		copy(nid.SzTip[:], tip)

		ok, _, addErr := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
		if ok == 0 {
			ctrl.status.set("win32-shell-notify", false, "", addErr.Error())
		} else {
			ctrl.status.set("win32-shell-notify", true, "", "Shell_NotifyIconW active")
		}
		hwndCh <- hwnd

		defer func() {
			_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		}()

		var m winMsg
		for {
			r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if int32(r) <= 0 {
				break
			}
			_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&m)))
		}
	}()

	hwnd := <-hwndCh
	go func() {
		<-ctx.Done()
		if hwnd != 0 {
			_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
		}
	}()

	return func() {
		if hwnd != 0 {
			_, _, _ = procPostMessageW.Call(uintptr(hwnd), wmClose, 0, 0)
		}
		<-doneCh
	}
}

func showWin32PopupMenu(hwnd syscall.Handle, ctrl *trayController) {
	menuRaw, _, _ := procCreatePopupMenu.Call()
	if menuRaw == 0 {
		return
	}
	defer func() { _, _, _ = procDestroyMenu.Call(menuRaw) }()

	appendItem := func(flags uintptr, id uintptr, label string) {
		var ptr uintptr
		if label != "" {
			u16, _ := syscall.UTF16PtrFromString(label)
			ptr = uintptr(unsafe.Pointer(u16))
		}
		_, _, _ = procAppendMenuW.Call(menuRaw, flags, id, ptr)
	}
	appendItem(mfString, cmdOpenWorkbench, "打开 Vantaloom 工作台")
	appendItem(mfString, cmdOpenFolder, "打开便携存储目录")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdRestart, "重启后台服务")
	appendItem(mfString, cmdQuit, "退出 Vantaloom")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWnd.Call(uintptr(hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(
		menuRaw,
		tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		0,
		uintptr(hwnd),
		0,
	)
	switch cmd {
	case cmdOpenWorkbench:
		go ctrl.choose("open")
	case cmdOpenFolder:
		go ctrl.choose("folder")
	case cmdRestart:
		go ctrl.choose("restart")
	case cmdQuit:
		go ctrl.choose("quit")
	}
}
