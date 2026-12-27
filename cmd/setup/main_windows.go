//go:build windows && setup_embed

package main

import (
	"archive/zip"
	"bytes"
	"cloudmount/internal/installwin"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

//go:embed distribution.zip
var payload []byte

//go:embed distribution.sha256
var expected string
var names = []string{"CloudMount.exe", "CloudMount.ico", "Help.html", "ConfigurationGuide.png", "README.md", "CHANGELOG.md", "THIRD_PARTY.txt", "LICENSE", "NOTICE", "rclone-COPYING.txt", "GO-LICENSES.txt", "Get-Rclone.cmd", "Get-Rclone.ps1", "Install.cmd", "Install.ps1", "Uninstall.ps1", "Uninstall.exe", "SHA256SUMS.txt", "OpenList-AGPL-3.0.txt", "OpenList-SOURCE.txt"}

func verify() (map[string][]byte, error) {
	h := sha256.Sum256(payload)
	if hex.EncodeToString(h[:]) != strings.TrimSpace(expected) {
		return nil, errors.New("内置安装包 SHA-256 校验失败")
	}
	z, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil || (len(z.File) != len(names) && len(z.File) != len(names)+1) {
		return nil, errors.New("安装包内容不完整")
	}
	allowed := map[string]bool{}
	actualNames := append([]string(nil), names...)
	if len(z.File) == len(names)+1 {
		actualNames = append(actualNames, installwin.OpenListArchiveName)
	}
	for _, n := range actualNames {
		allowed[n] = true
	}
	out := map[string][]byte{}
	var total uint64
	for _, f := range z.File {
		if !allowed[f.Name] || out[f.Name] != nil || !f.Mode().IsRegular() || (f.UncompressedSize64 > 32<<20 && (f.Name != installwin.OpenListArchiveName || f.UncompressedSize64 != 59999218)) {
			return nil, errors.New("安装包含未知或不安全文件")
		}
		total += f.UncompressedSize64
		if total > 96<<20 {
			return nil, errors.New("安装包超出允许大小")
		}
		r, e := f.Open()
		if e != nil {
			return nil, e
		}
		b, e := io.ReadAll(io.LimitReader(r, int64(f.UncompressedSize64)+1))
		r.Close()
		if e != nil || uint64(len(b)) != f.UncompressedSize64 {
			return nil, errors.New("安装包读取失败")
		}
		if f.Name == installwin.OpenListArchiveName && fmtHash(b) != installwin.OpenListArchiveHash {
			return nil, errors.New("官方 OpenList 固定发行包校验失败")
		}
		out[f.Name] = b
	}
	for _, n := range actualNames {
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
	if len(seen) != len(actualNames)-1 {
		return nil, errors.New("校验清单不完整")
	}
	return out, nil
}
func fmtHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func main() {
	runtime.LockOSThread()
	files, err := verify()
	if err != nil {
		if len(os.Args) > 1 {
			os.Exit(2)
		}
		installwin.Say("CloudMount 安装失败", err.Error(), 0x10)
		os.Exit(2)
	}
	if len(os.Args) == 2 && os.Args[1] == "--self-test" {
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "--test-install" {
		target, e := installwin.TestTarget(os.Args[2])
		if e != nil {
			os.Exit(3)
		}
		l, closeLog := installwin.TestLog(target, "setup-isolated")
		defer closeLog()
		if e = installwin.InstallFiles(target, files, l); e != nil {
			l.Print(e)
			os.Exit(4)
		}
		if e = installwin.TestRegister(target, l); e != nil {
			l.Print(e)
			os.Exit(5)
		}
		return
	}
	if len(os.Args) != 1 {
		os.Exit(2)
	}
	if installwin.Say("CloudMount 安装向导", "安装或更新 CloudMount 到当前 Windows 用户（离线版包括独立 OpenList v4.2.10，首次打开网盘引导时验证解包；不自动启动）。创建桌面与开始菜单快捷方式、卸载入口；保留账户、任务历史和缓存，不安装驱动。请先安全卸载并退出旧版。继续？", 0x34) != 6 {
		return
	}
	l, closeLog, path := installwin.Log("setup")
	defer closeLog()
	fail := func(stage string, e error) {
		l.Printf("%s: %v", stage, e)
		installwin.Say("CloudMount 安装未完成", stage+"："+e.Error()+"\n日志："+path, 0x10)
	}
	target, e := installwin.Target()
	if e != nil {
		fail("读取安装目录", e)
		return
	}
	release, e := installwin.Lock(target)
	if e != nil {
		fail("检查正在运行的程序", e)
		return
	}
	locked := true
	defer func() {
		if locked {
			release()
		}
	}()
	if e = installwin.InstallFiles(target, files, l); e != nil {
		fail("安装文件", e)
		return
	}
	setupPath, _ := os.Executable()
	if e = installwin.CopyAdjacentEngine(setupPath, target, l); e != nil {
		l.Printf("Optional rclone: %v", e)
	}
	if e = installwin.Register(target, "2.5.3", l); e != nil {
		fail("创建快捷方式与卸载入口（文件已安装，可重试）", e)
		return
	}
	release()
	locked = false
	if !installwin.CheckEngine(target) {
		installwin.Say("CloudMount 已安装", "安装成功。尚未发现独立 rclone 引擎，请按程序组件说明从官方获取；WinFsp 驱动需单独安装。", 0x40)
	} else {
		installwin.Say("CloudMount 已安装", "安装成功。已保留原组件、账户和缓存。", 0x40)
	}
	if e = installwin.Launch(filepath.Join(target, "CloudMount.exe")); e != nil {
		fail("启动已安装程序", e)
	}
}
