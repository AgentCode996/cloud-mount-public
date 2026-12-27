//go:build windows

package installwin

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var k32 = syscall.NewLazyDLL("kernel32.dll")
var a32 = syscall.NewLazyDLL("advapi32.dll")
var shell = syscall.NewLazyDLL("shell32.dll")
var ole = syscall.NewLazyDLL("ole32.dll")

func U(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
func P(s string) uintptr { return uintptr(unsafe.Pointer(U(s))) }
func Say(title, text string, flags uintptr) uintptr {
	v, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, P(text), P(title), flags)
	return v
}
func KnownFolder(id uintptr) (string, error) {
	b := make([]uint16, 32768)
	r, _, _ := shell.NewProc("SHGetFolderPathW").Call(0, id, 0, 0, uintptr(unsafe.Pointer(&b[0])))
	if int32(r) < 0 {
		return "", fmt.Errorf("读取 Windows 已知目录失败 HRESULT=0x%08x", uint32(r))
	}
	p := syscall.UTF16ToString(b)
	if p == "" || !filepath.IsAbs(p) {
		return "", errors.New("Windows 已知目录无效")
	}
	return p, nil
}
func Target() (string, error) {
	p, e := KnownFolder(0x1c)
	if e != nil {
		return "", e
	}
	return filepath.Join(p, "Programs", "CloudMount"), nil
}
func Log(name string) (*log.Logger, func(), string) {
	d, e := KnownFolder(0x1c)
	if e != nil {
		d = os.TempDir()
	}
	d = filepath.Join(d, "CloudMount", "logs")
	if os.MkdirAll(d, 0700) != nil {
		d = os.TempDir()
	}
	p := filepath.Join(d, name+".log")
	f, e := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if e != nil {
		return log.New(os.Stderr, "", log.LstdFlags), func() {}, ""
	}
	return log.New(f, "", log.LstdFlags), func() { f.Close() }, p
}
func plainPath(p string) error {
	if _, e := os.Lstat(p); os.IsNotExist(e) {
		return nil
	} else if e != nil {
		return e
	}
	v, e := syscall.GetFileAttributes(U(p))
	if e != nil {
		return e
	}
	if v&0x400 != 0 {
		return fmt.Errorf("拒绝重解析点：%s", filepath.Base(p))
	}
	return nil
}
func Lock(target string) (func(), error) {
	h, _, e := k32.NewProc("CreateMutexW").Call(0, 0, P("Local\\CloudMount-GUI-v1"))
	if h == 0 {
		return nil, fmt.Errorf("安装互斥初始化失败：%v", e)
	}
	release := func() { syscall.CloseHandle(syscall.Handle(h)) }
	if e == syscall.Errno(183) {
		release()
		return nil, errors.New("CloudMount 正在运行。请先安全卸载并退出。")
	}
	snap, er := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if er != nil {
		release()
		return nil, fmt.Errorf("无法检查进程：%w", er)
	}
	defer syscall.CloseHandle(snap)
	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for er = syscall.Process32First(snap, &pe); er == nil; er = syscall.Process32Next(snap, &pe) {
		n := strings.ToLower(syscall.UTF16ToString(pe.ExeFile[:]))
		if n != "cloudmount.exe" && n != "rclone.exe" {
			continue
		}
		ph, er := syscall.OpenProcess(0x1000, false, pe.ProcessID)
		if er != nil {
			continue
		}
		b := make([]uint16, 32768)
		size := uint32(len(b))
		r, _, _ := k32.NewProc("QueryFullProcessImageNameW").Call(uintptr(ph), 0, uintptr(unsafe.Pointer(&b[0])), uintptr(unsafe.Pointer(&size)))
		syscall.CloseHandle(ph)
		if r != 0 && strings.EqualFold(filepath.Clean(syscall.UTF16ToString(b[:size])), filepath.Join(target, n)) {
			release()
			return nil, errors.New("安装目录的挂载引擎或程序仍在运行，请安全卸载后退出。")
		}
	}
	return release, nil
}

// File installation is staged in the destination volume; old known files are
// backed up and restored on failure. Unknown files (rclone/config) are untouched.
const OpenListArchiveName = "openlist-v4.2.10-windows-amd64.zip"
const OpenListArchiveHash = "e5317fb186a541558421ffebd4b0b9579d0292f9e884025f0b85994bbf6c7c81"

func checkedArchive(p string) bool {
	if plainPath(p) != nil {
		return false
	}
	f, e := os.Open(p)
	if e != nil {
		return false
	}
	defer f.Close()
	fi, e := f.Stat()
	if e != nil || !fi.Mode().IsRegular() || fi.Size() != 59999218 {
		return false
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	return e == nil && fmt.Sprintf("%x", h.Sum(nil)) == OpenListArchiveHash
}
func InstallFiles(target string, files map[string][]byte, l *log.Logger) error {
	if !filepath.IsAbs(target) {
		return errors.New("目标必须是绝对路径")
	}
	if e := plainPath(filepath.Dir(target)); e != nil {
		return e
	}
	if e := plainPath(target); e != nil {
		return e
	}
	if e := os.MkdirAll(target, 0700); e != nil {
		return fmt.Errorf("创建安装目录：%w", e)
	}
	if _, ok := files[OpenListArchiveName]; ok {
		p := filepath.Join(target, OpenListArchiveName)
		if _, e := os.Lstat(p); e == nil && !checkedArchive(p) {
			return errors.New("安装目录已有不同的 OpenList 发行包，未覆盖；请核对现有组件")
		} else if e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	stage, e := os.MkdirTemp(target, ".cm-install-")
	if e != nil {
		return fmt.Errorf("创建临时安装目录：%w", e)
	}
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.RemoveAll(stage)
		}
	}()
	backup := filepath.Join(stage, "backup")
	if e = os.Mkdir(backup, 0700); e != nil {
		return e
	}
	var done []string
	rollback := func() {
		defer func() {
			if keepStage {
				l.Printf("Rollback incomplete; backup retained in %s", stage)
			}
		}()
		for i := len(done) - 1; i >= 0; i-- {
			n := done[i]
			if e := os.Remove(filepath.Join(target, n)); e != nil && !os.IsNotExist(e) {
				keepStage = true
				l.Printf("Rollback remove %s: %v", n, e)
			}
			if _, e := os.Stat(filepath.Join(backup, n)); e == nil {
				if e = os.Rename(filepath.Join(backup, n), filepath.Join(target, n)); e != nil {
					keepStage = true
					l.Printf("Rollback restore %s: %v", n, e)
				}
			}
		}
	}
	for n, b := range files {
		if n == "" || filepath.Base(n) != n || strings.ContainsAny(n, "/\\:") {
			return errors.New("不安全安装文件名")
		}
		if e = plainPath(filepath.Join(target, n)); e != nil {
			return e
		}
		if e = os.WriteFile(filepath.Join(stage, n), b, 0600); e != nil {
			return fmt.Errorf("暂存 %s：%w", n, e)
		}
	}
	for n := range files {
		dst := filepath.Join(target, n)
		if fi, er := os.Lstat(dst); er == nil {
			if !fi.Mode().IsRegular() {
				rollback()
				return fmt.Errorf("目标 %s 不是普通文件", n)
			}
			if e = os.Rename(dst, filepath.Join(backup, n)); e != nil {
				rollback()
				return fmt.Errorf("备份 %s：%w", n, e)
			}
		} else if !os.IsNotExist(er) {
			rollback()
			return er
		}
		done = append(done, n)
		if e = os.Rename(filepath.Join(stage, n), dst); e != nil {
			rollback()
			return fmt.Errorf("安装 %s：%w", n, e)
		}
	}
	l.Printf("Payload committed: %d known files; existing unrelated files retained", len(files))
	return nil
}

// Native Windows IShellLinkW / IPersistFile COM, no PowerShell or WScript.
type guid struct {
	A    uint32
	B, C uint16
	D    [8]byte
}

var clsid = guid{0x00021401, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
var iidLink = guid{0x000214f9, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
var iidPersist = guid{0x0000010b, 0, 0, [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}

func comCall(obj uintptr, index int, args ...uintptr) uintptr {
	vt := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vt + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}
func hr(r uintptr, step string) error {
	if int32(r) < 0 {
		return fmt.Errorf("%s HRESULT=0x%08x", step, uint32(r))
	}
	return nil
}
func CreateShortcut(path, exe, target, icon string) error {
	r, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if e := hr(r, "初始化 COM"); e != nil {
		return e
	}
	defer ole.NewProc("CoUninitialize").Call()
	var obj uintptr
	r, _, _ = ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1, uintptr(unsafe.Pointer(&iidLink)), uintptr(unsafe.Pointer(&obj)))
	if e := hr(r, "创建快捷方式"); e != nil {
		return e
	}
	defer comCall(obj, 2)
	for _, v := range []struct {
		i int
		a []uintptr
		n string
	}{{20, []uintptr{P(exe)}, "SetPath"}, {9, []uintptr{P(target)}, "SetWorkingDirectory"}, {17, []uintptr{P(icon), 0}, "SetIconLocation"}, {7, []uintptr{P("CloudMount 云盘挂载")}, "SetDescription"}} {
		if e := hr(comCall(obj, v.i, v.a...), v.n); e != nil {
			return e
		}
	}
	var persist uintptr
	if e := hr(comCall(obj, 0, uintptr(unsafe.Pointer(&iidPersist)), uintptr(unsafe.Pointer(&persist))), "查询 IPersistFile"); e != nil {
		return e
	}
	defer comCall(persist, 2)
	return hr(comCall(persist, 6, P(path), 1), "保存快捷方式")
}

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\CloudMount`

func setReg(key, name, value string) error {
	var h uintptr
	var disposition uint32
	r, _, _ := a32.NewProc("RegCreateKeyExW").Call(uintptr(syscall.HKEY_CURRENT_USER), P(key), 0, 0, 0, 0x0002, 0, uintptr(unsafe.Pointer(&h)), uintptr(unsafe.Pointer(&disposition)))
	if r != 0 {
		return syscall.Errno(r)
	}
	defer syscall.RegCloseKey(syscall.Handle(h))
	b, _ := syscall.UTF16FromString(value)
	r, _, _ = a32.NewProc("RegSetValueExW").Call(h, P(name), 0, 1, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	return nil
}
func deleteRegTree(key string) error {
	r, _, _ := a32.NewProc("RegDeleteTreeW").Call(uintptr(syscall.HKEY_CURRENT_USER), P(key))
	if r != 0 && r != 2 {
		return syscall.Errno(r)
	}
	return nil
}
func Register(target, version string, l *log.Logger) error {
	desktop, e := KnownFolder(0x10)
	if e != nil {
		return e
	}
	programs, e := KnownFolder(0x2)
	if e != nil {
		return e
	}
	group := filepath.Join(programs, "CloudMount")
	if e = os.MkdirAll(group, 0700); e != nil {
		return e
	}
	exe := filepath.Join(target, "CloudMount.exe")
	for _, p := range []string{filepath.Join(desktop, "CloudMount.lnk"), filepath.Join(group, "CloudMount.lnk")} {
		if e = CreateShortcut(p, exe, target, filepath.Join(target, "CloudMount.ico")); e != nil {
			return fmt.Errorf("快捷方式 %s：%w", filepath.Base(p), e)
		}
		l.Printf("Shortcut created: %s", filepath.Base(p))
	}
	props := map[string]string{"DisplayName": "CloudMount", "DisplayVersion": version, "Publisher": "CloudMount", "InstallLocation": target, "DisplayIcon": filepath.Join(target, "CloudMount.ico"), "UninstallString": "\"" + filepath.Join(target, "Uninstall.exe") + "\""}
	for k, v := range props {
		if e = setReg(uninstallKey, k, v); e != nil {
			return fmt.Errorf("卸载注册信息 %s：%w", k, e)
		}
	}
	l.Print("Uninstall registered in HKCU")
	return nil
}
func Launch(exe string) error { c := exec.Command(exe); c.Dir = filepath.Dir(exe); return c.Start() }

const engineHash = "a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7"

func checkedEngine(p string) bool {
	if plainPath(p) != nil {
		return false
	}
	f, e := os.Open(p)
	if e != nil {
		return false
	}
	defer f.Close()
	fi, e := f.Stat()
	if e != nil || !fi.Mode().IsRegular() {
		return false
	}
	h := sha256.New()
	_, e = io.Copy(h, f)
	return e == nil && fmt.Sprintf("%x", h.Sum(nil)) == engineHash
}
func CheckEngine(target string) bool { return checkedEngine(filepath.Join(target, "rclone.exe")) }
func CopyAdjacentEngine(setup, target string, l *log.Logger) error {
	src := filepath.Join(filepath.Dir(setup), "rclone.exe")
	dst := filepath.Join(target, "rclone.exe")
	if _, e := os.Lstat(dst); !os.IsNotExist(e) {
		return nil
	}
	if !checkedEngine(src) {
		return nil
	}
	f, e := os.Open(src)
	if e != nil {
		return e
	}
	defer f.Close()
	out, e := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	_, e = io.Copy(out, f)
	ce := out.Close()
	if e != nil || ce != nil || !checkedEngine(dst) {
		_ = os.Remove(dst)
		return errors.New("独立官方 rclone 复制校验失败")
	}
	l.Print("Verified adjacent official rclone copied without overwrite")
	return nil
}

func GetReg(key, name string) (string, error) {
	var h syscall.Handle
	if e := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, U(key), 0, syscall.KEY_QUERY_VALUE, &h); e != nil {
		return "", e
	}
	defer syscall.RegCloseKey(h)
	var typ, size uint32
	if e := syscall.RegQueryValueEx(h, U(name), nil, &typ, nil, &size); e != nil || typ != syscall.REG_SZ || size > 65536 || size < 2 {
		return "", errors.New("注册信息不可读")
	}
	b := make([]uint16, size/2)
	if e := syscall.RegQueryValueEx(h, U(name), nil, &typ, (*byte)(unsafe.Pointer(&b[0])), &size); e != nil {
		return "", e
	}
	return syscall.UTF16ToString(b), nil
}
func removeRegValue(key, name string) error {
	var h syscall.Handle
	if e := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, U(key), 0, 0x0002, &h); e != nil {
		return e
	}
	defer syscall.RegCloseKey(h)
	r, _, _ := a32.NewProc("RegDeleteValueW").Call(uintptr(h), P(name))
	if r != 0 && r != 2 {
		return syscall.Errno(r)
	}
	return nil
}
func shortcutTarget(path string) (string, error) {
	r, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2)
	if e := hr(r, "初始化 COM"); e != nil {
		return "", e
	}
	defer ole.NewProc("CoUninitialize").Call()
	var obj uintptr
	r, _, _ = ole.NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&clsid)), 0, 1, uintptr(unsafe.Pointer(&iidLink)), uintptr(unsafe.Pointer(&obj)))
	if e := hr(r, "读取快捷方式"); e != nil {
		return "", e
	}
	defer comCall(obj, 2)
	var persist uintptr
	if e := hr(comCall(obj, 0, uintptr(unsafe.Pointer(&iidPersist)), uintptr(unsafe.Pointer(&persist))), "查询 IPersistFile"); e != nil {
		return "", e
	}
	defer comCall(persist, 2)
	if e := hr(comCall(persist, 5, P(path), 0), "加载快捷方式"); e != nil {
		return "", e
	}
	b := make([]uint16, 32768)
	if e := hr(comCall(obj, 3, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 0, 0), "读取快捷方式目标"); e != nil {
		return "", e
	}
	return syscall.UTF16ToString(b), nil
}
func Unregister(target string, l *log.Logger) error {
	exe := filepath.Join(target, "CloudMount.exe")
	desktop, e := KnownFolder(0x10)
	if e != nil {
		return e
	}
	programs, e := KnownFolder(0x2)
	if e != nil {
		return e
	}
	group := filepath.Join(programs, "CloudMount")
	for _, p := range []string{filepath.Join(desktop, "CloudMount.lnk"), filepath.Join(group, "CloudMount.lnk")} {
		if _, er := os.Lstat(p); os.IsNotExist(er) {
			continue
		}
		v, er := shortcutTarget(p)
		if er != nil {
			return er
		}
		if strings.EqualFold(v, exe) {
			if er = os.Remove(p); er != nil {
				return er
			}
		}
	}
	_ = os.Remove(group)
	const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
	v, _ := GetReg(runKey, "CloudMount")
	if strings.EqualFold(v, "\""+exe+"\" --login") || strings.EqualFold(strings.Trim(v, "\""), exe) {
		if e = removeRegValue(runKey, "CloudMount"); e != nil {
			return e
		}
	}
	if v, e = GetReg(uninstallKey, "InstallLocation"); e == nil && strings.EqualFold(v, target) {
		if e = deleteRegTree(uninstallKey); e != nil {
			return e
		}
	}
	l.Print("Owned shortcuts, startup and HKCU uninstall registration removed")
	return nil
}

var OwnedNames = []string{"CloudMount.exe", "CloudMount.ico", "Help.html", "ConfigurationGuide.png", "README.md", "CHANGELOG.md", "THIRD_PARTY.txt", "LICENSE", "NOTICE", "rclone-COPYING.txt", "GO-LICENSES.txt", "Get-Rclone.cmd", "Get-Rclone.ps1", "Install.cmd", "Install.ps1", "Uninstall.ps1", "SHA256SUMS.txt", "Uninstall.exe", "OpenList-AGPL-3.0.txt", "OpenList-SOURCE.txt"}

func RemoveFiles(target string, skipSelf bool, l *log.Logger) error {
	if e := plainPath(target); e != nil {
		return e
	}
	for _, n := range OwnedNames {
		if skipSelf && n == "Uninstall.exe" {
			continue
		}
		p := filepath.Join(target, n)
		if e := plainPath(p); e != nil {
			return e
		}
		if e := os.Remove(p); e != nil && !os.IsNotExist(e) {
			return fmt.Errorf("卸载 %s：%w", n, e)
		}
	}
	if p := filepath.Join(target, OpenListArchiveName); checkedArchive(p) {
		if e := os.Remove(p); e != nil {
			return e
		}
	}
	l.Print("Owned files removed; rclone, independent OpenList extracted data/config, account settings, task history, and caches preserved")
	return nil
}

// Isolated self-test targets must be new directories or already carry our marker.
func TestTarget(target string) (string, error) {
	if !filepath.IsAbs(target) || !strings.HasPrefix(filepath.Base(target), "CloudMount-InstallTest-") {
		return "", errors.New("隔离测试目录名称必须以 CloudMount-InstallTest- 开头")
	}
	p := filepath.Clean(target)
	if e := plainPath(filepath.Dir(p)); e != nil {
		return "", e
	}
	if e := plainPath(p); e != nil {
		return "", e
	}
	if _, e := os.Stat(p); os.IsNotExist(e) {
		if e = os.Mkdir(p, 0700); e != nil {
			return "", e
		}
		if e = os.WriteFile(filepath.Join(p, ".cloudmount-install-test"), []byte("CloudMount installer isolation v1"), 0600); e != nil {
			return "", e
		}
	} else {
		b, e := os.ReadFile(filepath.Join(p, ".cloudmount-install-test"))
		if e != nil || string(b) != "CloudMount installer isolation v1" {
			return "", errors.New("已有目录不是本程序创建的独立测试目录")
		}
	}
	return p, nil
}
func TestRegister(target string, l *log.Logger) error {
	p := filepath.Join(target, "test-only.lnk")
	exe := filepath.Join(target, "CloudMount.exe")
	if e := CreateShortcut(p, exe, target, filepath.Join(target, "CloudMount.ico")); e != nil {
		return e
	}
	v, e := shortcutTarget(p)
	if e != nil || !strings.EqualFold(v, exe) {
		return errors.New("原生快捷方式回读不匹配")
	}
	l.Print("Isolated COM shortcut round-trip verified")
	return nil
}

func TestLog(target, name string) (*log.Logger, func()) {
	f, e := os.OpenFile(filepath.Join(target, name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e != nil {
		return log.New(os.Stderr, "", log.LstdFlags), func() {}
	}
	return log.New(f, "", log.LstdFlags), func() { f.Close() }
}
