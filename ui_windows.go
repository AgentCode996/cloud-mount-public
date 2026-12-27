//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var u32 = syscall.NewLazyDLL("user32.dll")
var g32 = syscall.NewLazyDLL("gdi32.dll")
var shell32 = syscall.NewLazyDLL("shell32.dll")
var getModuleHandle = kernel32.NewProc("GetModuleHandleW")
var pRegister = u32.NewProc("RegisterClassExW")
var pCreate = u32.NewProc("CreateWindowExW")
var pDef = u32.NewProc("DefWindowProcW")
var pShow = u32.NewProc("ShowWindow")
var pUpdate = u32.NewProc("UpdateWindow")
var pGetMessage = u32.NewProc("GetMessageW")
var pTranslate = u32.NewProc("TranslateMessage")
var pDispatch = u32.NewProc("DispatchMessageW")
var pQuit = u32.NewProc("PostQuitMessage")
var pPost = u32.NewProc("PostMessageW")
var pSetText = u32.NewProc("SetWindowTextW")
var pGetText = u32.NewProc("GetWindowTextW")
var pGetTextLength = u32.NewProc("GetWindowTextLengthW")
var pSend = u32.NewProc("SendMessageW")
var pEnable = u32.NewProc("EnableWindow")
var pMessage = u32.NewProc("MessageBoxW")
var pDestroy = u32.NewProc("DestroyWindow")
var pCursor = u32.NewProc("LoadCursorW")
var pIcon = u32.NewProc("LoadIconW")
var pFont = g32.NewProc("CreateFontW")
var pDeleteObject = g32.NewProc("DeleteObject")
var pExecute = shell32.NewProc("ShellExecuteW")
var pDpi = u32.NewProc("SetProcessDPIAware")
var pGetDC = u32.NewProc("GetDC")
var pReleaseDC = u32.NewProc("ReleaseDC")
var pGetDeviceCaps = g32.NewProc("GetDeviceCaps")

const (
	wmCommand    = 0x111
	wmDestroy    = 2
	wmClose      = 0x10
	wmFont       = 0x30
	wmApp        = 0x8000
	wsChild      = 0x40000000
	wsVisible    = 0x10000000
	wsTabstop    = 0x10000
	wsBorder     = 0x800000
	wsVScroll    = 0x200000
	wsOverlapped = 0x00CA0000
	cbAdd        = 0x143
	cbReset      = 0x14B
	cbSetSel     = 0x14E
	cbGetSel     = 0x147
	cbGetText    = 0x148
	cbGetLen     = 0x149
	lbAdd        = 0x180
	lbReset      = 0x184
	lbGetSel     = 0x188
	lbSetSel     = 0x186
	bmCheck      = 0xF0
	bmSetCheck   = 0xF1
	idConfigure  = 101
	idRefresh    = 102
	idMount      = 103
	idUnmount    = 104
	idOpen       = 105
	idHelp       = 106
	idDriver     = 107
	idUC         = 108
	idStartup    = 109
	idDAV        = 110
	idUpdate     = 111
	idRestore    = 112
)

type wc struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClsExtra, WndExtra                 int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Class                        *uint16
	SmallIcon                          uintptr
}
type point struct{ X, Y int32 }
type msg struct {
	Hwnd           uintptr
	Message        uint32
	WParam, LParam uintptr
	Time           uint32
	Pt             point
	Private        uint32
}

func u(s string) *uint16   { p, _ := syscall.UTF16PtrFromString(s); return p }
func ptr(s string) uintptr { return uintptr(unsafe.Pointer(u(s))) }
func say(hwnd uintptr, title, body string, flags uintptr) uintptr {
	r, _, _ := pMessage.Call(hwnd, ptr(body), ptr(title), flags)
	return r
}
func set(hwnd uintptr, s string) { pSetText.Call(hwnd, ptr(s)) }
func textOf(hwnd uintptr) string {
	n, _, _ := pGetTextLength.Call(hwnd)
	b := make([]uint16, n+1)
	pGetText.Call(hwnd, uintptr(unsafe.Pointer(&b[0])), n+1)
	return syscall.UTF16ToString(b)
}
func send(w, m, a, b uintptr) uintptr { r, _, _ := pSend.Call(w, m, a, b); return r }
func combo(h uintptr, values []string, sel string) {
	send(h, cbReset, 0, 0)
	index := 0
	for i, s := range values {
		send(h, cbAdd, 0, ptr(s))
		if s == sel {
			index = i
		}
	}
	if len(values) > 0 {
		send(h, cbSetSel, uintptr(index), 0)
	}
}
func comboText(h uintptr) string {
	i := send(h, cbGetSel, 0, 0)
	if int32(i) == -1 {
		return ""
	}
	n := send(h, cbGetLen, i, 0)
	if int32(n) < 0 || n > 512 {
		return ""
	}
	b := make([]uint16, n+1)
	send(h, cbGetText, i, uintptr(unsafe.Pointer(&b[0])))
	return syscall.UTF16ToString(b)
}
func openPath(path string) error {
	r, _, _ := pExecute.Call(0, ptr("open"), ptr(path), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("无法打开：%s", path)
	}
	return nil
}

type gui struct {
	win, remote, path, drive, mode, readonly, status, list, dep uintptr
	buttons                                                     []uintptr
	font, titlefont                                             uintptr
	inst                                                        uintptr
	scale                                                       int
	engine                                                      *Engine
	busy                                                        bool
	results                                                     chan func()
	selected                                                    []Profile
	dir                                                         string
	startup                                                     uintptr
	exe                                                         string
	settings                                                    Settings
	settingsPath                                                string
	restoreButton                                               uintptr
}

var app *gui

func (g *gui) px(v int) uintptr { return uintptr(v * g.scale / 96) }
func (g *gui) control(class, text string, style uint32, x, y, w, h, id int) uintptr {
	hdl, _, _ := pCreate.Call(0, ptr(class), ptr(text), uintptr(wsChild|wsVisible|style), g.px(x), g.px(y), g.px(w), g.px(h), g.win, uintptr(id), g.inst, 0)
	if g.font != 0 {
		send(hdl, wmFont, g.font, 1)
	}
	return hdl
}
func (g *gui) label(t string, x, y, w, h int) uintptr {
	return g.control("STATIC", t, 0, x, y, w, h, 0)
}
func (g *gui) button(t string, x, y, w, h, id int) uintptr {
	hnd := g.control("BUTTON", t, wsTabstop, x, y, w, h, id)
	g.buttons = append(g.buttons, hnd)
	return hnd
}
func (g *gui) setBusy(b bool) {
	g.busy = b
	v := uintptr(1)
	if b {
		v = 0
	}
	for _, h := range g.buttons {
		pEnable.Call(h, v)
	}
	for _, h := range []uintptr{g.remote, g.path, g.drive, g.mode, g.readonly, g.startup} {
		pEnable.Call(h, v)
	}
}
func (g *gui) task(progress string, work func() func()) {
	if g.busy {
		return
	}
	g.setBusy(true)
	set(g.status, progress)
	go func() {
		result := work()
		g.results <- func() {
			g.setBusy(false)
			if result != nil {
				result()
			}
		}
		pPost.Call(g.win, wmApp, 0, 0)
	}()
}
func (g *gui) fail(err error) {
	set(g.status, "未完成： "+err.Error())
	say(g.win, Product, err.Error(), 0x30)
}
func (g *gui) refreshDrives() {
	sel := comboText(g.drive)
	ls := []string{}
	for i := 'Z'; i >= 'D'; i-- {
		s := string(i) + ":"
		if !occupied(s) {
			ls = append(ls, s)
		}
	}
	combo(g.drive, ls, sel)
}
func (g *gui) refreshProfiles() {
	send(g.list, lbReset, 0, 0)
	g.selected = g.engine.Profiles()
	for _, p := range g.selected {
		mode := "本地磁盘"
		if p.Network {
			mode = "网络磁盘"
		}
		rw := "只读"
		if !p.ReadOnly {
			rw = "可写"
		}
		state := "已出现"
		if !occupied(p.Drive) {
			state = "待核实/未出现"
		}
		send(g.list, lbAdd, 0, ptr(fmt.Sprintf("%s   %-10s  %s  %s  %s:%s", p.Drive, mode, rw, state, p.Remote, p.Path)))
	}
	if len(g.selected) > 0 {
		send(g.list, lbSetSel, 0, 0)
	}
	g.refreshDrives()
}
func (g *gui) refresh() {
	prev := comboText(g.remote)
	g.task("正在读取本地云盘配置…", func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		rem, err := g.engine.Remotes(ctx)
		return func() {
			if err != nil {
				g.fail(err)
				return
			}
			combo(g.remote, rem, prev)
			g.refreshProfiles()
			set(g.status, fmt.Sprintf("已读取 %d 个配置。首次使用请先添加云盘。", len(rem)))
		}
	})
}
func (g *gui) configure() {
	if len(g.engine.Profiles()) > 0 {
		say(g.win, Product, "请先卸载当前挂载，再修改账号配置。", 0x30)
		return
	}
	g.task("rclone 配置窗口已请求打开，完成后关闭控制台…", func() func() {
		if err := g.engine.EnsureDirs(); err != nil {
			return func() { g.fail(err) }
		}
		// Refresh engine after edits; never inspect config contents or token fields.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := g.engine.Close(ctx)
		cancel()
		if err != nil {
			return func() { g.fail(err) }
		}
		err = runConfigConsole(g.engine.Binary, g.engine.Config)
		return func() {
			if err != nil {
				set(g.status, "配置窗口退出；请检查配置结果。")
			}
			g.refresh()
		}
	})
}
func (g *gui) mount() {
	p := Profile{Remote: comboText(g.remote), Path: textOf(g.path), Drive: comboText(g.drive), Network: send(g.mode, cbGetSel, 0, 0) == 1, ReadOnly: send(g.readonly, bmCheck, 0, 0) == 1, CacheGiB: 5}
	if p.Remote == "" || p.Drive == "" {
		g.fail(fmt.Errorf("请选择云盘和可用盘符。"))
		return
	}
	if !p.ReadOnly {
		if say(g.win, "确认开启可写挂载", "可写挂载中的创建、修改、删除会同步到云盘。请确认备份并承担同步风险，关闭文件后等待上传完成再卸载。是否继续？", 0x34) != 6 {
			return
		}
	}
	if !driverPresent() {
		say(g.win, "WinFsp 未检测到", "本工具需要 WinFsp 提供虚拟盘驱动。请点击「组件说明」访问官方安装页面。安装驱动可能要求管理员权限；本工具不会自动下载安装。", 0x30)
		return
	}
	g.task("正在建立挂载；请等待引擎返回…", func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		err := g.engine.Mount(ctx, p)
		return func() {
			g.refreshProfiles()
			if err != nil {
				g.fail(err)
				return
			}
			if occupied(p.Drive) {
				set(g.status, "已挂载 "+p.Drive+"；可打开资源管理器。")
			} else {
				set(g.status, "引擎已返回，但系统暂未显示盘符；请稍候确认。")
			}
		}
	})
}
func (g *gui) chosen() (Profile, bool) {
	i := int32(send(g.list, lbGetSel, 0, 0))
	if i < 0 || int(i) >= len(g.selected) {
		return Profile{}, false
	}
	return g.selected[i], true
}
func (g *gui) unmount() {
	p, ok := g.chosen()
	if !ok {
		g.fail(fmt.Errorf("请在挂载列表中选择一个盘符。"))
		return
	}
	if say(g.win, "安全卸载", "请确认已关闭此盘符内的所有文件和资源管理器窗口；可写盘必须等待上传完成。是否卸载 "+p.Drive+"？", 0x34) != 6 {
		return
	}
	g.task("正在检查写缓存并安全卸载…", func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := g.engine.Unmount(ctx, p.Drive)
		return func() {
			g.refreshProfiles()
			if err != nil {
				g.fail(err)
				return
			}
			set(g.status, "已卸载 "+p.Drive)
		}
	})
}
func (g *gui) openDrive() {
	p, ok := g.chosen()
	if !ok || !occupied(p.Drive) {
		g.fail(fmt.Errorf("请选择实际已挂载的盘符。"))
		return
	}
	if err := openPath(p.Drive + "\\"); err != nil {
		g.fail(err)
	}
}
func (g *gui) close() {
	if g.busy {
		say(g.win, Product, "当前操作尚未完成，请稍候。", 0x40)
		return
	}
	if len(g.engine.Profiles()) > 0 {
		say(g.win, Product, "为保护云端文件，请先逐一安全卸载当前挂载，再退出。", 0x30)
		return
	}
	g.task("正在退出挂载引擎…", func() func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := g.engine.Close(ctx)
		return func() {
			if err != nil {
				g.fail(err)
				return
			}
			pDestroy.Call(g.win)
		}
	})
}
func (g *gui) makeControls() {
	headline := g.label("CloudMount   云盘挂载", 24, 16, 730, 36)
	send(headline, wmFont, g.titlefont, 1)
	title := g.label("一键连接已授权云盘 · 选择本地磁盘或网络磁盘", 24, 58, 730, 26)
	send(title, wmFont, g.font, 1)
	g.dep = g.label("组件：正在检查…", 24, 91, 738, 27)
	g.label("已配置云盘", 24, 133, 130, 28)
	g.remote = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 155, 130, 330, 190, 201)
	g.button("WebDAV 图形配置", 500, 130, 150, 30, idDAV)
	g.button("刷新", 662, 130, 88, 30, idRefresh)
	g.button("其他配置", 24, 306, 120, 42, idConfigure)
	g.label("云盘目录（空为根）", 24, 176, 130, 28)
	g.path = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 155, 173, 595, 32, 202)
	g.label("盘符", 24, 220, 130, 28)
	g.drive = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 155, 216, 140, 190, 203)
	g.label("挂载类型", 315, 220, 95, 28)
	g.mode = g.control("COMBOBOX", "", 0x3|wsTabstop, 415, 216, 335, 140, 204)
	combo(g.mode, []string{"本地磁盘（固定驱动器）", "本地网络磁盘（网络驱动器）"}, "本地磁盘（固定驱动器）")
	g.readonly = g.control("BUTTON", "只读挂载（推荐，取消勾选将允许云端文件变更）", 0x3|wsTabstop, 154, 264, 596, 32, 205)
	send(g.readonly, bmSetCheck, 1, 0)
	g.button("挂载所选云盘", 155, 306, 195, 42, idMount)
	g.button("组件说明", 365, 306, 150, 42, idDriver)
	g.button("国内网盘接入说明", 530, 306, 220, 42, idUC)
	g.label("本工具管理的挂载", 24, 366, 730, 30)
	g.list = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x100, 24, 398, 726, 136, 206)
	g.button("在资源管理器打开", 24, 550, 200, 36, idOpen)
	g.button("安全卸载选中盘符", 240, 550, 200, 36, idUnmount)
	g.button("检查更新", 455, 550, 132, 36, idUpdate)
	g.button("帮助 / 版本", 600, 550, 150, 36, idHelp)
	g.startup = g.control("BUTTON", "Windows 登录时启动本工具", 0x3|wsTabstop, 24, 592, 320, 30, idStartup)
	g.restoreButton = g.button("登录恢复：未设置", 350, 592, 400, 30, idRestore)
	g.showRestore()
	if startupEnabled(g.exe) {
		send(g.startup, bmSetCheck, 1, 0)
	}
	g.status = g.label("状态：就绪。", 24, 625, 726, 44)
	if g.engine.Binary == "" {
		set(g.dep, "组件：缺少已校验 rclone。点击组件说明；程序不会自动下载。")
	} else if driverPresent() {
		set(g.dep, "组件：检测到 WinFsp 文件；实际挂载时会验证驱动是否可用。")
	} else {
		set(g.dep, "组件：未检测到 WinFsp。请先安装官方 WinFsp 驱动。")
	}
	g.refreshDrives()
}
func driverPresent() bool {
	for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("ProgramW6432")} {
		if base == "" {
			continue
		}
		for _, dll := range []string{"winfsp-x64.dll", "winfsp-a64.dll", "winfsp-x86.dll"} {
			if fi, err := os.Stat(filepath.Join(base, "WinFsp", "bin", dll)); err == nil && !fi.IsDir() {
				return true
			}
		}
	}
	return false
}
func wndProc(h, m, w, l uintptr) uintptr {
	g := app
	if g != nil {
		switch m {
		case wmApp:
			select {
			case fn := <-g.results:
				fn()
			default:
			}
			return 0
		case wmCommand:
			if g.busy {
				return 0
			}
			switch w & 0xffff {
			case idStartup:
				desired := send(g.startup, bmCheck, 0, 0) == 1
				if err := setStartup(g.exe, desired); err != nil {
					say(h, Product, "未能修改登录启动设置。", 0x30)
				}
				if startupEnabled(g.exe) {
					send(g.startup, bmSetCheck, 1, 0)
				} else {
					send(g.startup, bmSetCheck, 0, 0)
				}
			case idRestore:
				g.configureRestore()
			case idUpdate:
				g.updateDialog()
			case idDAV:
				g.davDialog()
			case idConfigure:
				g.configure()
			case idRefresh:
				g.refresh()
			case idMount:
				g.mount()
			case idUnmount:
				g.unmount()
			case idOpen:
				g.openDrive()
			case idDriver:
				_ = openPath(filepath.Join(g.dir, "Help.html"))
			case idUC:
				say(h, "国内网盘接入说明", "目前未核实 UC、迅雷、夸克、光鸭提供可直接挂载的官方通用接口；百度网盘虽有官方 OAuth 文件 API，尚需开发者资格和专用适配。rclone 无上述原生后端。\n\n如果你的服务方提供经过授权的 WebDAV / SMB / S3 接口，请通过「添加 / 配置账号」选择对应后端。不要把浏览器 Cookie、验证码或账号密码交给第三方。\n\n此版本不能直接登录上述五家网盘。", 0x40)
			case idHelp:
				if err := openPath(filepath.Join(g.dir, "Help.html")); err != nil {
					say(h, Product+" v"+Version, "首次配置账号，选择盘符与模式后挂载；需 WinFsp，推荐只读。退出前先安全卸载。", 0x40)
				}
			}
			return 0
		case wmClose:
			g.close()
			return 0
		case wmDestroy:
			pQuit.Call(0)
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
func main() {
	runtime.LockOSThread()
	_, _, _ = pDpi.Call()
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Dir(exe)
	if len(os.Args) > 1 && os.Args[1] == "--version" {
		fmt.Println(Product + " v" + Version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--self-test" {
		s := occupied("C:")
		if !s {
			os.Exit(2)
		}
		fmt.Println("Win32 drive query OK")
		return
	}
	mutex, _, mutexErr := kernel32.NewProc("CreateMutexW").Call(0, 0, ptr("Local\\CloudMount-GUI-v1"))
	if mutex == 0 {
		say(0, Product, "无法初始化单实例保护。", 0x30)
		return
	}
	defer syscall.CloseHandle(syscall.Handle(mutex))
	if mutexErr == syscall.Errno(183) {
		say(0, Product, "CloudMount 已在运行，请打开现有窗口。", 0x40)
		return
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		local = os.TempDir()
	}
	data := filepath.Join(local, "CloudMount")
	bin := filepath.Join(dir, "rclone.exe")
	if !matchesSHA256(bin, officialEngineSHA256) {
		bin, _ = exec.LookPath("rclone.exe")
		if !matchesSHA256(bin, officialEngineSHA256) {
			bin = ""
		}
	}
	inst, _, _ := getModuleHandle.Call(0)
	cursor, _, _ := pCursor.Call(0, 32512)
	icon, _, _ := pIcon.Call(inst, 101)
	if icon == 0 {
		icon, _, _ = pIcon.Call(0, 32512)
	}
	g := &gui{inst: inst, scale: 96, engine: NewEngine(bin, filepath.Join(data, "config", "rclone.conf"), filepath.Join(data, "cache")), results: make(chan func(), 4), dir: dir, exe: exe}
	g.settingsPath = filepath.Join(data, "preferences.json")
	g.settings, _ = loadSettings(g.settingsPath)
	app = g
	dc, _, _ := pGetDC.Call(0)
	if dc != 0 {
		dpi, _, _ := pGetDeviceCaps.Call(dc, 88)
		if dpi >= 72 && dpi <= 240 {
			g.scale = int(dpi)
		}
		pReleaseDC.Call(0, dc)
	}
	class := u("CloudMountMainWindow")
	c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(wndProc), Instance: inst, Icon: icon, Cursor: cursor, Background: 16, Class: class, SmallIcon: icon}
	if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
		say(0, Product, "无法初始化窗口。", 0x10)
		return
	}
	g.font, _, _ = pFont.Call(uintptr(int32(-int32(g.px(17)))), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, ptr("Microsoft YaHei UI"))
	g.titlefont, _, _ = pFont.Call(uintptr(int32(-int32(g.px(24)))), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, ptr("Microsoft YaHei UI"))
	hwnd, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(class)), ptr(Product+"  v"+Version), wsOverlapped, 0x80000000, 0x80000000, g.px(800), g.px(705), 0, 0, inst, 0)
	if hwnd == 0 {
		say(0, Product, "无法创建窗口。", 0x10)
		return
	}
	g.win = hwnd
	g.makeControls()
	pShow.Call(hwnd, 1)
	pUpdate.Call(hwnd)
	if bin == "" {
		set(g.status, "请按组件说明单独获取已校验的官方 rclone，再重启。")
	} else if len(os.Args) > 1 && os.Args[1] == "--login" && startupEnabled(exe) && g.settings.AutoMount != nil {
		g.restoreLogin()
	} else {
		g.refresh()
	}
	var msg msg
	for {
		r, _, _ := pGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		pTranslate.Call(uintptr(unsafe.Pointer(&msg)))
		pDispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
	if g.font != 0 {
		pDeleteObject.Call(g.font)
	}
	if g.titlefont != 0 {
		pDeleteObject.Call(g.titlefont)
	}
	_ = strings.Builder{} // no shell commands are built from user input
}

var davHwnd, davName, davURL, davUser, davPass uintptr
var davRegistered bool

func (g *gui) davDialog() {
	if len(g.engine.Profiles()) > 0 {
		say(g.win, Product, "请先安全卸载当前盘符再修改配置。", 0x30)
		return
	}
	cname := u("CloudMountDAVDialog")
	if !davRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(davProc), Instance: g.inst, Background: 16, Class: cname}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		davRegistered = true
	}
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cname)), ptr("新增已授权 WebDAV"), wsOverlapped, 0x80000000, 0x80000000, g.px(580), g.px(360), g.win, 0, g.inst, 0)
	if w == 0 {
		return
	}
	davHwnd = w
	parent := g.win
	g.win = w
	g.label("仅使用服务商正式提供的 HTTPS WebDAV 地址。", 20, 15, 520, 28)
	g.label("显示名称", 20, 58, 110, 27)
	davName = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 140, 55, 400, 30, 301)
	g.label("HTTPS 地址", 20, 102, 110, 27)
	davURL = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 140, 99, 400, 30, 302)
	g.label("账户", 20, 146, 110, 27)
	davUser = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 140, 143, 400, 30, 303)
	g.label("密码", 20, 190, 110, 27)
	davPass = g.control("EDIT", "", wsBorder|wsTabstop|0x80|0x20, 140, 187, 400, 30, 304)
	g.control("BUTTON", "保存配置", wsTabstop, 260, 243, 130, 38, 401)
	g.control("BUTTON", "取消", wsTabstop, 409, 243, 130, 38, 402)
	g.win = parent
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func davClose() {
	g := app
	w := davHwnd
	davHwnd = 0
	set(davPass, "")
	pEnable.Call(g.win, 1)
	pDestroy.Call(w)
	u32.NewProc("SetForegroundWindow").Call(g.win)
}
func davProc(h, m, w, l uintptr) uintptr {
	g := app
	if m == wmClose {
		davClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 402:
			davClose()
			return 0
		case 401:
			name, endpoint, user, pass := strings.TrimSpace(textOf(davName)), strings.TrimSpace(textOf(davURL)), textOf(davUser), textOf(davPass)
			if err := validateDAV(name, endpoint); err != nil {
				say(h, Product, err.Error(), 0x30)
				return 0
			}
			if say(h, Product, "凭据会保存在本机 rclone 配置中；不会发送给本工具的服务器。请确认你有权使用该服务。保存配置？", 0x34) != 6 {
				return 0
			}
			davClose()
			g.task("正在保存 WebDAV 配置…", func() func() {
				ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
				defer c()
				err := g.engine.CreateDAV(ctx, name, endpoint, user, pass)
				return func() {
					if err != nil {
						g.fail(err)
					} else {
						g.refresh()
					}
				}
			})
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}

func (g *gui) showRestore() {
	p := g.settings.AutoMount
	if p == nil {
		set(g.restoreButton, "登录恢复：未设置（点击设置）")
	} else {
		set(g.restoreButton, "登录恢复： "+p.Drive+" "+p.Remote+"（只读；点击取消）")
	}
}
func (g *gui) configureRestore() {
	if g.settings.AutoMount != nil {
		if say(g.win, Product, "取消已保存的登录自动恢复？不会卸载当前挂载。", 0x34) != 6 {
			return
		}
		n := g.settings
		n.AutoMount = nil
		if err := saveSettings(g.settingsPath, n); err != nil {
			g.fail(err)
			return
		}
		g.settings = n
		g.showRestore()
		return
	}
	if !startupEnabled(g.exe) {
		say(g.win, Product, "请先勾选 Windows 登录时启动本工具。", 0x30)
		return
	}
	p, ok := g.chosen()
	if !ok || !occupied(p.Drive) {
		say(g.win, Product, "请先成功挂载并选择一个盘符。", 0x30)
		return
	}
	if !p.ReadOnly {
		say(g.win, Product, "为避免开机时意外上传、覆盖、删除文件，自动恢复仅支持只读挂载。", 0x30)
		return
	}
	if say(g.win, Product, "今后 Windows 登录时自动连接 "+p.Remote+":"+p.Path+" 至 "+p.Drive+"（只读）。仅限此已授权配置，遇盘符冲突会跳过。确定启用？", 0x34) != 6 {
		return
	}
	n := g.settings
	n.AutoMount = &p
	if err := saveSettings(g.settingsPath, n); err != nil {
		g.fail(err)
		return
	}
	g.settings = n
	g.showRestore()
}
func (g *gui) restoreLogin() {
	p := g.settings.AutoMount
	if p == nil || !p.ReadOnly || !driverPresent() {
		g.refresh()
		return
	}
	g.task("正在恢复已授权的只读挂载…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 90*time.Second)
		defer c()
		e := g.engine.Mount(ctx, *p)
		return func() {
			g.refreshProfiles()
			if e != nil {
				g.fail(e)
			} else {
				g.refresh()
			}
		}
	})
}

var updateHwnd, updateURL uintptr
var updateRegistered bool

func (g *gui) updateDialog() {
	cname := u("CloudMountUpdateDialog")
	if !updateRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(updateProc), Instance: g.inst, Background: 16, Class: cname}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		updateRegistered = true
	}
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cname)), ptr("版本与检查更新 · v"+Version), wsOverlapped, 0x80000000, 0x80000000, g.px(650), g.px(300), g.win, 0, g.inst, 0)
	if w == 0 {
		return
	}
	updateHwnd = w
	parent := g.win
	g.win = w
	g.label("当前版本：v"+Version+"；更新源须由你指定", 20, 15, 600, 30)
	if g.settings.UpdateURL == "" {
		g.label("更新源未配置。", 20, 50, 600, 30)
	} else {
		g.label("已配置更新源；仅手动检查。", 20, 50, 600, 30)
	}
	g.label("可信 HTTPS 发行清单地址（JSON）", 20, 86, 600, 30)
	updateURL = g.control("EDIT", g.settings.UpdateURL, wsBorder|wsTabstop|0x80, 20, 120, 600, 32, 501)
	g.control("BUTTON", "保存并检查", wsTabstop, 230, 178, 180, 38, 601)
	g.control("BUTTON", "取消", wsTabstop, 430, 178, 180, 38, 602)
	g.win = parent
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func updateClose() {
	g := app
	w := updateHwnd
	updateHwnd = 0
	pEnable.Call(g.win, 1)
	pDestroy.Call(w)
	u32.NewProc("SetForegroundWindow").Call(g.win)
}
func updateProc(h, m, w, l uintptr) uintptr {
	g := app
	if m == wmClose {
		updateClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 602:
			updateClose()
			return 0
		case 601:
			raw := strings.TrimSpace(textOf(updateURL))
			if raw != "" {
				if _, err := secureURL(raw); err != nil {
					say(h, Product, err.Error(), 0x30)
					return 0
				}
			}
			n := g.settings
			n.UpdateURL = raw
			if err := saveSettings(g.settingsPath, n); err != nil {
				say(h, Product, err.Error(), 0x30)
				return 0
			}
			g.settings = n
			updateClose()
			if raw == "" {
				set(g.status, "更新源未配置。")
				return 0
			}
			g.checkUpdate(raw)
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
func (g *gui) checkUpdate(raw string) {
	g.task("正在检查可信更新源…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		m, e := fetchManifest(ctx, updateClient(), raw)
		return func() {
			if e != nil {
				g.fail(e)
				return
			}
			yes, e := newer(m.Version, Version)
			if e != nil {
				g.fail(e)
				return
			}
			if !yes {
				set(g.status, "当前版本未发现更新。")
				return
			}
			if say(g.win, "发现新版 v"+m.Version, fmt.Sprintf("发行说明：\n%s\n\n大小：%.1f MB。\n下载地址：%s\nSHA-256 仅校验清单声明的内容，不代表发行者身份。下载校验 ZIP 后，由你决定是否安装。确定下载？", m.Notes, float64(m.Size)/1048576, m.URL), 0x34) != 6 {
				set(g.status, "已取消下载。")
				return
			}
			g.downloadUpdate(m)
		}
	})
}
func (g *gui) downloadUpdate(m ReleaseManifest) {
	g.task("正在下载并校验安装包…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 10*time.Minute)
		defer c()
		p, e := downloadRelease(ctx, updateClient(), m, filepath.Join(filepath.Dir(g.settingsPath), "updates"))
		return func() {
			if e != nil {
				g.fail(e)
				return
			}
			set(g.status, "新版 ZIP 已校验，可在下载目录手动安装。")
			if say(g.win, Product, "校验通过。请安全卸载当前挂载并退出本工具，再解压安装新版本。是否打开下载目录？", 0x34) == 6 {
				_ = openPath(filepath.Dir(p))
			}
		}
	})
}
