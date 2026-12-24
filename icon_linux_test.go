package main

import "testing"

func TestTrayPixmaps(t *testing.T) {
	icons, err := trayPixmaps()
	if err != nil || len(icons) == 0 {
		t.Fatalf("decode: %v", err)
	}
	for _, icon := range icons {
		if len(icon.Data) != int(icon.Width*icon.Height)*4 || icon.Data[0] != 0 {
			t.Fatal("wrong size or missing transparent corner")
		}
		var ink, paper bool
		for i := 0; i < len(icon.Data); i += 4 {
			if icon.Data[i] != 255 {
				continue
			}
			ink = ink || icon.Data[i+1] < 40
			paper = paper || icon.Data[i+1] > 160
		}
		if !ink || !paper {
			t.Fatalf("missing logo at size %d", icon.Width)
		}
	}
}
