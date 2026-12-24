//go:build darwin

// Pure-Go zero-CGO macOS `NSStatusItem` + `NSMenu` driver via `github.com/ebitengine/purego` and
// `purego/objc` dynamic symbol loading (`libobjc.A.dylib`, `Foundation`, `AppKit`, `CoreGraphics`).
// Never invokes `/usr/bin/clang` and never requires Xcode Command Line Tools on end-user Macs.
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"

	"vantaloom.dev/sdk/go/proc"
)

const macOSTrayHelperFlag = "--macos-tray-helper"

func init() {
	if slices.Contains(os.Args[1:], macOSTrayHelperFlag) {
		runtime.LockOSThread()
	}
}

func nsString(s string) objc.ID {
	// Include trailing NUL byte so Objective-C `stringWithUTF8String:` reads a valid C string.
	buf := append([]byte(s), 0)
	return objc.ID(objc.GetClass("NSString")).Send(objc.RegisterName("stringWithUTF8String:"), &buf[0])
}

func emitHelperLine(line string) {
	fmt.Fprintln(os.Stdout, line)
}

func hasAquaWindowServerSession() bool {
	cgHandle, err := purego.Dlopen("/System/Library/Frameworks/CoreGraphics.framework/CoreGraphics", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		return false
	}
	sym, err := purego.Dlsym(cgHandle, "CGSessionCopyCurrentDictionary")
	if err != nil || sym == 0 {
		return false
	}
	var copySessionDict func() uintptr
	purego.RegisterFunc(&copySessionDict, sym)
	dict := copySessionDict()
	if dict == 0 {
		return false
	}
	if cfHandle, cfErr := purego.Dlopen("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL); cfErr == nil {
		if relSym, rErr := purego.Dlsym(cfHandle, "CFRelease"); rErr == nil && relSym != 0 {
			var cfRelease func(uintptr)
			purego.RegisterFunc(&cfRelease, relSym)
			cfRelease(dict)
		}
	}
	return true
}

// Keep strong Go package references so neither ObjC objects nor callbacks are collected.
var (
	pinnedStatusItem objc.ID
	pinnedMenu       objc.ID
	pinnedDelegate   objc.ID
)

func runMacOSPureGoTrayHelper() int {
	if !hasAquaWindowServerSession() {
		emitHelperLine("HEADLESS:no active macOS Aqua WindowServer GUI session")
		return 2
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/Foundation.framework/Foundation", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		emitHelperLine("ERR:dlopen Foundation failed: " + err.Error())
		return 1
	}
	if _, err := purego.Dlopen("/System/Library/Frameworks/AppKit.framework/AppKit", purego.RTLD_LAZY|purego.RTLD_GLOBAL); err != nil {
		emitHelperLine("ERR:dlopen AppKit failed: " + err.Error())
		return 1
	}

	selOnOpen := objc.RegisterName("onOpen:")
	selOnFolder := objc.RegisterName("onFolder:")
	selOnRestart := objc.RegisterName("onRestart:")
	selOnQuit := objc.RegisterName("onQuit:")
	selAppDidFinish := objc.RegisterName("applicationDidFinishLaunching:")
	selAppReopen := objc.RegisterName("applicationShouldHandleReopen:hasVisibleWindows:")

	delegateClass, err := objc.RegisterClass(
		"VTLPureGoTrayDelegate",
		objc.GetClass("NSObject"),
		nil,
		nil,
		[]objc.MethodDef{
			{
				Cmd: selOnOpen,
				Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
					emitHelperLine("ACTION:open")
				},
			},
			{
				Cmd: selOnFolder,
				Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
					emitHelperLine("ACTION:folder")
				},
			},
			{
				Cmd: selOnRestart,
				Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
					emitHelperLine("ACTION:restart")
				},
			},
			{
				Cmd: selOnQuit,
				Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID) {
					emitHelperLine("ACTION:quit")
				},
			},
			{
				Cmd: selAppDidFinish,
				Fn: func(self objc.ID, _ objc.SEL, _ objc.ID) {
					sysBar := objc.ID(objc.GetClass("NSStatusBar")).Send(objc.RegisterName("systemStatusBar"))
					// NSVariableStatusItemLength == -1.0 (CGFloat / float64 on 64-bit Darwin)
					pinnedStatusItem = objc.Send[objc.ID](sysBar, objc.RegisterName("statusItemWithLength:"), float64(-1.0))
					pinnedStatusItem.Send(objc.RegisterName("retain"))

					btn := pinnedStatusItem.Send(objc.RegisterName("button"))
					if btn != 0 {
						data := objc.ID(objc.GetClass("NSData")).Send(objc.RegisterName("dataWithBytes:length:"), &trayPNG[0], uintptr(len(trayPNG)))
						image := objc.ID(objc.GetClass("NSImage")).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("initWithData:"), data)
						if image == 0 {
							emitHelperLine("ERR:cannot decode tray icon")
							return
						}
						// NSSize is two CGFloat values on both supported macOS architectures.
						image.Send(objc.RegisterName("setSize:"), struct{ Width, Height float64 }{18, 18})
						btn.Send(objc.RegisterName("setImage:"), image)
						image.Send(objc.RegisterName("release"))
						btn.Send(objc.RegisterName("setToolTip:"), nsString("Vantaloom"))
					}

					menuAlloc := objc.ID(objc.GetClass("NSMenu")).Send(objc.RegisterName("alloc"))
					pinnedMenu = menuAlloc.Send(objc.RegisterName("initWithTitle:"), nsString("Vantaloom"))

					addItem := func(title string, action objc.SEL, keyEq string) {
						item := pinnedMenu.Send(
							objc.RegisterName("addItemWithTitle:action:keyEquivalent:"),
							nsString(title),
							action,
							nsString(keyEq),
						)
						if item != 0 {
							item.Send(objc.RegisterName("setTarget:"), self)
						}
					}

					addItem("打开 Vantaloom 工作台", selOnOpen, "")
					addItem("打开便携存储目录", selOnFolder, "")
					sep := objc.ID(objc.GetClass("NSMenuItem")).Send(objc.RegisterName("separatorItem"))
					pinnedMenu.Send(objc.RegisterName("addItem:"), sep)
					addItem("重启后台服务", selOnRestart, "")
					addItem("退出 Vantaloom", selOnQuit, "q")

					pinnedStatusItem.Send(objc.RegisterName("setMenu:"), pinnedMenu)
					emitHelperLine("READY")
				},
			},
			{
				Cmd: selAppReopen,
				Fn: func(_ objc.ID, _ objc.SEL, _ objc.ID, _ bool) bool {
					emitHelperLine("ACTION:open")
					return true
				},
			},
		},
	)
	if err != nil {
		emitHelperLine("ERR:register delegate class failed: " + err.Error())
		return 1
	}

	// Exit automatically if parent supervisor process closes stdin pipe.
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()

	nsApp := objc.ID(objc.GetClass("NSApplication")).Send(objc.RegisterName("sharedApplication"))
	// NSApplicationActivationPolicyAccessory == 1
	nsApp.Send(objc.RegisterName("setActivationPolicy:"), int64(1))
	pinnedDelegate = objc.ID(delegateClass).Send(objc.RegisterName("alloc")).Send(objc.RegisterName("init"))
	nsApp.Send(objc.RegisterName("setDelegate:"), pinnedDelegate)
	nsApp.Send(objc.RegisterName("run"))
	return 0
}

func maybeRunPlatformHelper() {
	if slices.Contains(os.Args[1:], macOSTrayHelperFlag) {
		os.Exit(runMacOSPureGoTrayHelper())
	}
}

func startPlatformTray(ctx context.Context, ctrl *trayController) func() {
	helper, stdin, stdout, err := startTrayHelper(ctx)
	if err != nil {
		ctrl.status.set("macos-nsstatusitem", false, "", err.Error())
		return func() {}
	}

	readyCh := make(chan struct{}, 1)
	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			switch {
			case line == "READY":
				ctrl.status.set("macos-nsstatusitem", true, "", "Pure-Go AppKit NSStatusItem active (zero CGO)")
				select {
				case readyCh <- struct{}{}:
				default:
				}
			case strings.HasPrefix(line, "HEADLESS:"):
				ctrl.status.set("macos-nsstatusitem", false, "", strings.TrimPrefix(line, "HEADLESS:"))
				select {
				case readyCh <- struct{}{}:
				default:
				}
			case strings.HasPrefix(line, "ERR:"):
				ctrl.status.set("macos-nsstatusitem", false, "", strings.TrimPrefix(line, "ERR:"))
				select {
				case readyCh <- struct{}{}:
				default:
				}
			case strings.HasPrefix(line, "ACTION:"):
				ctrl.choose(strings.TrimPrefix(line, "ACTION:"))
			}
		}
	}()

	select {
	case <-readyCh:
	case <-time.After(1500 * time.Millisecond):
		if b, _, _, _ := ctrl.status.snapshot(); b == "" {
			ctrl.status.set("macos-nsstatusitem", false, "", "initializing AppKit NSStatusItem")
		}
	}

	return func() {
		_ = stdin.Close()
		_ = helper.KillTree()
	}
}

// startTrayHelper runs this program once more for the icon, which needs a main thread of its own. It talks over its pipes.
func startTrayHelper(ctx context.Context) (helper *proc.ManagedProcess, stdin, stdout *os.File, err error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, nil, err
	}
	inR, stdin, err := os.Pipe()
	if err != nil {
		return nil, nil, nil, err
	}
	stdout, outW, err := os.Pipe()
	if err != nil {
		_, _ = inR.Close(), stdin.Close()
		return nil, nil, nil, err
	}
	helper, err = proc.Start(ctx, proc.Spec{Path: exe, Args: []string{macOSTrayHelperFlag}, Env: proc.UserEnviron(), Stdin: inR, Stdout: outW})
	_, _ = inR.Close(), outW.Close()
	if err != nil {
		_, _ = stdin.Close(), stdout.Close()
		return nil, nil, nil, err
	}
	return helper, stdin, stdout, nil
}
