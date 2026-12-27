//go:build windows && setup_embed

package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

//go:embed distribution.zip
var payload []byte

//go:embed distribution.sha256
var expected string
var names = []string{"CloudMount.exe", "CloudMount.ico", "Help.html", "ConfigurationGuide.png", "README.md", "CHANGELOG.md", "THIRD_PARTY.txt", "LICENSE", "NOTICE", "rclone-COPYING.txt", "GO-LICENSES.txt", "Get-Rclone.cmd", "Get-Rclone.ps1", "Install.cmd", "Install.ps1", "Uninstall.ps1", "SHA256SUMS.txt"}

func verify() (map[string][]byte, error) {
	h := sha256.Sum256(payload)
	if hex.EncodeToString(h[:]) != strings.TrimSpace(expected) {
		return nil, errors.New("内置安装包 SHA-256 校验失败")
	}
	z, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil || len(z.File) != len(names) {
		return nil, errors.New("安装包内容不完整")
	}
	allowed := map[string]bool{}
	for _, n := range names {
		allowed[n] = true
	}
	out := map[string][]byte{}
	var total uint64
	for _, f := range z.File {
		if !allowed[f.Name] || out[f.Name] != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > 32<<20 {
			return nil, errors.New("安装包含未知或不安全文件")
		}
		total += f.UncompressedSize64
		if total > 64<<20 {
			return nil, errors.New("安装包超出允许大小")
		}
		r, e := f.Open()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(r, 32<<20+1))
		r.Close()
		if e != nil || uint64(len(b)) != f.UncompressedSize64 {
			return nil, errors.New("安装包读取失败")
		}
		out[f.Name] = b
	}
	for _, n := range names {
		if _, ok := out[n]; !ok {
			return nil, errors.New("安装包缺失文件")
		}
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out["SHA256SUMS.txt"])), "\n") {
		hash, name, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "  ")
		if !ok || !allowed[name] || name == "SHA256SUMS.txt" || seen[name] {
			return nil, errors.New("校验清单异常")
		}
		sum := sha256.Sum256(out[name])
		if !strings.EqualFold(hash, hex.EncodeToString(sum[:])) {
			return nil, errors.New("包内校验失败：" + name)
		}
		seen[name] = true
	}
	if len(seen) != len(names)-1 {
		return nil, errors.New("校验清单不完整")
	}
	return out, nil
}
func say(text string, flags uintptr) uintptr {
	t, _ := syscall.UTF16PtrFromString(text)
	title, _ := syscall.UTF16PtrFromString("CloudMount 安装向导")
	v, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(title)), flags)
	return v
}
func main() {
	files, err := verify()
	if err != nil {
		if len(os.Args) > 1 && os.Args[1] == "--self-test" {
			os.Exit(2)
		}
		say(err.Error(), 0x10)
		os.Exit(2)
	}
	if len(os.Args) > 1 && os.Args[1] == "--self-test" {
		return
	}
	if say("安装或更新 CloudMount 到当前 Windows 用户。\n将创建桌面和开始菜单快捷方式，保留原账户设置、缓存与第三方组件。\n请先安全卸载已有云盘并关闭程序。不会自行下载驱动。\n继续？", 0x34) != 6 {
		return
	}
	d, err := os.MkdirTemp("", "CloudMount-Setup-")
	if err != nil {
		say("无法创建安装临时目录。", 0x10)
		os.Exit(3)
	}
	defer os.RemoveAll(d)
	for _, n := range names {
		if err = os.WriteFile(filepath.Join(d, n), files[n], 0600); err != nil {
			say("安装包解压失败。", 0x10)
			_ = os.RemoveAll(d)
			os.Exit(3)
		}
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-File", filepath.Join(d, "Install.ps1"))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	if err = cmd.Run(); err != nil {
		say(fmt.Sprintf("安装未确认完成。错误：%v。\n请核对旧程序是否关闭、脚本执行策略和权限；本程序不会绕过系统策略。", err), 0x10)
		_ = os.RemoveAll(d)
		os.Exit(4)
	}
	say("安装成功，已启动 CloudMount。若缺少官方 rclone / WinFsp，按程序组件指引单独安装。", 0x40)
}
