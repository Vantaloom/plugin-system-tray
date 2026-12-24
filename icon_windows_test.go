package main

import "testing"

func TestTrayIcon(t *testing.T) {
	module, _, _ := procGetModuleHandleW.Call(0)
	for _, handle := range []uintptr{0, module} {
		icon, err := loadTrayIcon(handle)
		if err != nil || icon == 0 {
			t.Fatalf("load icon: %v", err)
		}
		if ok, _, err := procDestroyIcon.Call(icon); ok == 0 {
			t.Fatalf("destroy icon: %v", err)
		}
	}
}
