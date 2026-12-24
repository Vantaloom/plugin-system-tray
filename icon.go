package main

import _ "embed"

// The 256px app icon from the official Windows resource pack. Also used by
// unbranded development builds, the AppKit helper and the Linux SNI service.
//
//go:embed icon.png
var trayPNG []byte
