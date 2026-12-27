//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

type winRect struct{ Left, Top, Right, Bottom int32 }

func themeLabel(s string) string {
	if s == "dark" {
		return "深色"
	}
	if s == "light" {
		return "浅色"
	}
	return "跟随系统"
}
func systemDark() bool {
	path, _ := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`)
	name, _ := syscall.UTF16PtrFromString("AppsUseLightTheme")
	var key syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, path, 0, syscall.KEY_QUERY_VALUE, &key) != nil {
		return false
	}
	defer syscall.RegCloseKey(key)
	var typ, size uint32
	size = 4
	var value uint32 = 1
	if syscall.RegQueryValueEx(key, name, nil, &typ, (*byte)(unsafe.Pointer(&value)), &size) != nil || typ != syscall.REG_DWORD {
		return false
	}
	return value == 0
}
func color(r, g, b uint32) uintptr { return uintptr(r | g<<8 | b<<16) }
func (g *gui) saveTheme() {
	next := g.settings
	switch comboText(g.themeChoice) {
	case "深色":
		next.Theme = "dark"
	case "浅色":
		next.Theme = "light"
	default:
		next.Theme = ""
	}
	if err := saveSettings(g.settingsPath, next); err != nil {
		g.fail(err)
		combo(g.themeChoice, []string{"跟随系统", "浅色", "深色"}, themeLabel(g.settings.Theme))
		return
	}
	g.settings = next
	g.applyTheme()
}
func (g *gui) applyTheme() {
	g.dark = g.settings.Theme == "dark" || g.settings.Theme == "" && systemDark()
	bg, field := color(243, 247, 252), color(255, 255, 255)
	if g.dark {
		bg, field = color(25, 35, 49), color(35, 49, 66)
	}
	a, _, _ := g32.NewProc("CreateSolidBrush").Call(bg)
	b, _, _ := g32.NewProc("CreateSolidBrush").Call(field)
	oldA, oldB := g.themeBrush, g.themeControlBrush
	g.themeBrush = a
	g.themeControlBrush = b
	if oldA != 0 {
		pDeleteObject.Call(oldA)
	}
	if oldB != 0 {
		pDeleteObject.Call(oldB)
	}
	dwm := syscall.NewLazyDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute")
	if dwm.Find() == nil {
		var v int32
		if g.dark {
			v = 1
		}
		dwm.Call(g.win, 20, uintptr(unsafe.Pointer(&v)), 4)
	}
	u32.NewProc("RedrawWindow").Call(g.win, 0, 0, 0x185)
}
func (g *gui) controlColor(msg, dc, child uintptr) uintptr {
	if g.themeBrush == 0 {
		return 0
	}
	fg, bg, field := color(22, 42, 61), color(243, 247, 252), color(255, 255, 255)
	if g.dark {
		fg, bg, field = color(235, 242, 250), color(25, 35, 49), color(35, 49, 66)
	}
	brush := g.themeBrush
	if msg != 0x138 {
		bg = field
		brush = g.themeControlBrush
	}
	g32.NewProc("SetTextColor").Call(dc, fg)
	g32.NewProc("SetBkColor").Call(dc, bg)
	return brush
}
