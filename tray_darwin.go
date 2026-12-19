//go:build darwin

package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const cocoaTrayObjCSource = `
#import <Cocoa/Cocoa.h>
#include <stdio.h>

@interface VTLTrayDelegate : NSObject <NSApplicationDelegate>
@property (strong, nonatomic) NSStatusItem *statusItem;
@end

@implementation VTLTrayDelegate

- (void)emit:(NSString *)cmd {
    fprintf(stdout, "ACTION:%s\n", [cmd UTF8String]);
    fflush(stdout);
}

- (void)onOpen:(id)sender    { [self emit:@"open"]; }
- (void)onFolder:(id)sender  { [self emit:@"folder"]; }
- (void)onRestart:(id)sender { [self emit:@"restart"]; }
- (void)onQuit:(id)sender    { [self emit:@"quit"]; }

- (void)applicationDidFinishLaunching:(NSNotification *)notification {
    self.statusItem = [[NSStatusBar systemStatusBar] statusItemWithLength:NSVariableStatusItemLength];
    self.statusItem.button.title = @"VTL";
    self.statusItem.button.toolTip = @"Vantaloom 1.0";

    NSMenu *menu = [[NSMenu alloc] initWithTitle:@"Vantaloom"];
    [menu addItemWithTitle:@"打开 Vantaloom 工作台" action:@selector(onOpen:) keyEquivalent:@""];
    [menu addItemWithTitle:@"打开便携存储目录" action:@selector(onFolder:) keyEquivalent:@""];
    [menu addItem:[NSMenuItem separatorItem]];
    [menu addItemWithTitle:@"重启后台服务" action:@selector(onRestart:) keyEquivalent:@""];
    [menu addItemWithTitle:@"退出 Vantaloom" action:@selector(onQuit:) keyEquivalent:@"q"];
    for (NSMenuItem *item in menu.itemArray) {
        item.target = self;
    }
    self.statusItem.menu = menu;
    fprintf(stdout, "READY\n");
    fflush(stdout);
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)theApplication hasVisibleWindows:(BOOL)flag {
    [self emit:@"open"];
    return YES;
}
@end

int main(int argc, const char * argv[]) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        [app setActivationPolicy:NSApplicationActivationPolicyAccessory];
        VTLTrayDelegate *del = [[VTLTrayDelegate alloc] init];
        [app setDelegate:del];
        [app run];
    }
    return 0;
}
`

func startPlatformTray(ctx context.Context, ctrl *trayController) func() {
	helperDir := filepath.Join(ctrl.dataDir, "tray-helper")
	_ = os.MkdirAll(helperDir, 0o755)
	srcPath := filepath.Join(helperDir, "vtl_tray.m")
	binPath := filepath.Join(helperDir, "vtl_tray_helper")

	if _, err := os.Stat(binPath); err != nil {
		if err := os.WriteFile(srcPath, []byte(cocoaTrayObjCSource), 0o644); err != nil {
			ctrl.status.set("macos-nsstatusitem", false, "", "write cocoa helper failed: "+err.Error())
			return func() {}
		}
		buildCmd := exec.CommandContext(ctx, "/usr/bin/clang", "-x", "objective-c", "-fobjc-arc", "-framework", "Cocoa", "-O2", "-o", binPath, srcPath)
		if out, err := buildCmd.CombinedOutput(); err != nil {
			ctrl.status.set("macos-nsstatusitem", false, "", "clang cocoa compile unavailable: "+strings.TrimSpace(string(out)))
			return func() {}
		}
	}

	cmd := exec.CommandContext(ctx, binPath)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		ctrl.status.set("macos-nsstatusitem", false, "", err.Error())
		return func() {}
	}
	if err := cmd.Start(); err != nil {
		ctrl.status.set("macos-nsstatusitem", false, "", err.Error())
		return func() {}
	}
	ctrl.status.set("macos-nsstatusitem", true, "", "Cocoa NSStatusItem helper active")

	go func() {
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "ACTION:") {
				ctrl.handleAction(strings.TrimPrefix(line, "ACTION:"))
			}
		}
	}()

	return func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	}
}
