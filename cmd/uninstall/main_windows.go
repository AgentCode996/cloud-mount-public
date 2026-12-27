//go:build windows

package main

import (
	"cloudmount/internal/installwin"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	runtime.LockOSThread()
	if len(os.Args) == 3 && os.Args[1] == "--test-uninstall" {
		p, e := installwin.TestTarget(os.Args[2])
		if e != nil {
			os.Exit(2)
		}
		exe, _ := os.Executable()
		if strings.EqualFold(filepath.Dir(exe), p) {
			os.Exit(3)
		}
		l, closeLog := installwin.TestLog(p, "uninstall-isolated")
		defer closeLog()
		e = installwin.RemoveFiles(p, false, l)
		_ = os.Remove(filepath.Join(p, "test-only.lnk"))
		if e != nil {
			l.Print(e)
			os.Exit(2)
		}
		return
	}
	l, closeLog, path := installwin.Log("uninstall")
	defer closeLog()
	target, err := installwin.Target()
	if err != nil {
		report(err, path)
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--cleanup-parent" {
		pid, e := strconv.Atoi(os.Args[2])
		if e != nil || pid < 1 {
			os.Exit(2)
		}
		h, e := syscall.OpenProcess(0x100000, false, uint32(pid))
		if e == nil {
			_, _ = syscall.WaitForSingleObject(h, 15000)
			syscall.CloseHandle(h)
		}
		lock, e := installwin.Lock(target)
		if e != nil {
			l.Print(e)
			os.Exit(2)
		}
		defer lock()
		if e = installwin.RemoveFiles(target, false, l); e != nil {
			l.Print(e)
			report(e, path)
			os.Exit(2)
		}
		_ = os.Remove(target)
		return
	}
	exe, _ := os.Executable()
	if !strings.EqualFold(filepath.Clean(exe), filepath.Join(target, "Uninstall.exe")) {
		report(fmt.Errorf("请运行正式安装目录中的 Uninstall.exe"), path)
		return
	}
	if installwin.Say("CloudMount 卸载", "卸载程序及快捷方式，保留账号、任务历史、缓存和 rclone。请先安全卸载盘符并关闭程序。继续？", 0x34) != 6 {
		return
	}
	release, e := installwin.Lock(target)
	if e != nil {
		report(e, path)
		return
	}
	if e = installwin.Unregister(target, l); e != nil {
		release()
		report(e, path)
		return
	}
	if e = installwin.RemoveFiles(target, true, l); e != nil {
		release()
		report(e, path)
		return
	}
	d, e := os.MkdirTemp("", "CloudMount-Uninstall-")
	if e != nil {
		release()
		report(e, path)
		return
	}
	b, e := os.ReadFile(exe)
	helper := filepath.Join(d, "Uninstall.exe")
	if e == nil {
		e = os.WriteFile(helper, b, 0600)
	}
	if e != nil {
		release()
		report(e, path)
		return
	}
	installwin.Say("CloudMount 卸载", "程序已卸载，账户、缓存和独立 rclone 保留。", 0x40)
	release()
	p, e := os.StartProcess(helper, []string{helper, "--cleanup-parent", strconv.Itoa(os.Getpid())}, &os.ProcAttr{Dir: d, Files: []*os.File{os.Stdin, os.Stdout, os.Stderr}, Sys: &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}})
	if e == nil {
		_ = p.Release()
	} else {
		l.Print(e)
		report(fmt.Errorf("清理卸载程序自身失败：%w", e), path)
	}
	time.Sleep(30 * time.Millisecond)
}
func report(e error, path string) {
	installwin.Say("CloudMount 卸载未完成", e.Error()+"\n日志："+path, 0x10)
}
