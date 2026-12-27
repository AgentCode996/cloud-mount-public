//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"unsafe"
)

func configureChild(c *exec.Cmd, visible bool) {
	if visible {
		c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x10}
	} else {
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	}
}

var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var getLogicalDrives = kernel32.NewProc("GetLogicalDrives")

func occupied(s string) bool {
	if len(s) < 1 {
		return true
	}
	s = strings.ToUpper(s)
	if s[0] < 'A' || s[0] > 'Z' {
		return true
	}
	mask, _, _ := getLogicalDrives.Call()
	if mask == 0 {
		return true
	}
	return mask&(1<<uint(s[0]-'A')) != 0
}

func runConfigConsole(binary, config string) error {
	exe, err := syscall.UTF16PtrFromString(binary)
	if err != nil {
		return err
	}
	line, err := syscall.UTF16FromString(syscall.EscapeArg(binary) + " config --config " + syscall.EscapeArg(config))
	if err != nil {
		return err
	}
	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	if err = syscall.CreateProcess(exe, &line[0], nil, nil, false, 0x10, nil, nil, &si, &pi); err != nil {
		return err
	}
	defer syscall.CloseHandle(pi.Process)
	defer syscall.CloseHandle(pi.Thread)
	if _, err = syscall.WaitForSingleObject(pi.Process, syscall.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err = syscall.GetExitCodeProcess(pi.Process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("配置退出代码 %d", code)
	}
	return nil
}

const startupKey = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`

func regCommand(args ...string) ([]byte, error) {
	c := exec.Command("reg.exe", args...)
	configureChild(c, false)
	return c.Output()
}
func startupEnabled(exe string) bool {
	keypath, _ := syscall.UTF16PtrFromString("Software\\Microsoft\\Windows\\CurrentVersion\\Run")
	n, _ := syscall.UTF16PtrFromString("CloudMount")
	var key syscall.Handle
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, keypath, 0, syscall.KEY_QUERY_VALUE, &key) != nil {
		return false
	}
	defer syscall.RegCloseKey(key)
	var typ, size uint32
	if syscall.RegQueryValueEx(key, n, nil, &typ, nil, &size) != nil || typ != syscall.REG_SZ || size > 32768 || size < 2 {
		return false
	}
	b := make([]uint16, size/2)
	if syscall.RegQueryValueEx(key, n, nil, &typ, (*byte)(unsafe.Pointer(&b[0])), &size) != nil {
		return false
	}
	v := syscall.UTF16ToString(b)
	return strings.EqualFold(v, "\""+exe+"\" --login") || strings.EqualFold(strings.Trim(v, "\""), exe)
}
func setStartup(exe string, enabled bool) error {
	if enabled {
		_, err := regCommand("add", startupKey, "/v", "CloudMount", "/t", "REG_SZ", "/d", "\""+exe+"\" --login", "/f")
		return err
	}
	if !startupEnabled(exe) {
		return nil
	}
	_, err := regCommand("delete", startupKey, "/v", "CloudMount", "/f")
	return err
}

func runProviderConsole(binary, config, name, kind string) error {
	if !validName(name) || (kind != "drive" && kind != "onedrive" && kind != "dropbox") {
		return fmt.Errorf("不支持的官方授权类型")
	}
	exe, err := syscall.UTF16PtrFromString(binary)
	if err != nil {
		return err
	}
	line, err := syscall.UTF16FromString(syscall.EscapeArg(binary) + " config create " + syscall.EscapeArg(name) + " " + kind + " --config " + syscall.EscapeArg(config))
	if err != nil {
		return err
	}
	var si syscall.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	if err = syscall.CreateProcess(exe, &line[0], nil, nil, false, 0x10, nil, nil, &si, &pi); err != nil {
		return err
	}
	defer syscall.CloseHandle(pi.Process)
	defer syscall.CloseHandle(pi.Thread)
	if _, err = syscall.WaitForSingleObject(pi.Process, syscall.INFINITE); err != nil {
		return err
	}
	var code uint32
	if err = syscall.GetExitCodeProcess(pi.Process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("授权配置退出代码 %d", code)
	}
	return nil
}
