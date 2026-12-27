//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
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
	idBrowse     = 113
	idLog        = 114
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
func set(hwnd uintptr, s string) {
	pSetText.Call(hwnd, ptr(s))
	if app != nil && hwnd != 0 && hwnd == app.status {
		app.logs = append(app.logs, time.Now().Format("15:04:05")+" "+s)
		if len(app.logs) > 40 {
			app.logs = app.logs[len(app.logs)-40:]
		}
	}
}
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
	win, remote, path, drive, mode, readonly, status, list, dep                   uintptr
	buttons                                                                       []uintptr
	font, titlefont                                                               uintptr
	inst                                                                          uintptr
	scale                                                                         int
	engine                                                                        *Engine
	busy                                                                          bool
	results                                                                       chan func()
	selected                                                                      []Profile
	dir                                                                           string
	startup                                                                       uintptr
	exe                                                                           string
	settings                                                                      Settings
	settingsPath                                                                  string
	settingsError                                                                 string
	restoreButton                                                                 uintptr
	cacheChoice                                                                   uintptr
	logs                                                                          []string
	page                                                                          int
	pageBuilding                                                                  bool
	pages                                                                         [5][]uintptr
	accountList, summary, fileRemote, filePath, fileList, statsSummary, statsList uintptr
	remoteNames                                                                   []string
	browseRemote, browsePath                                                      string
	entries                                                                       []CloudEntry
	themeChoice, themeBrush, themeControlBrush                                    uintptr
	dark                                                                          bool
	transferQueue                                                                 *TransferQueue
	transferList                                                                  uintptr
	transferJobs                                                                  []TransferJob
	browseLoaded                                                                  bool
	accountStates                                                                 map[string]string
	openList                                                                      *OpenListManager
	issueButton                                                                   uintptr
	issueGlobal                                                                   uintptr
	issueBanner                                                                   string
	testMode                                                                      bool
}

var app *gui

func (g *gui) px(v int) uintptr { return uintptr(v * g.scale / 96) }
func (g *gui) control(class, text string, style uint32, x, y, w, h, id int) uintptr {
	hdl, _, _ := pCreate.Call(0, ptr(class), ptr(text), uintptr(wsChild|wsVisible|style), g.px(x), g.px(y), g.px(w), g.px(h), g.win, uintptr(id), g.inst, 0)
	if g.font != 0 {
		send(hdl, wmFont, g.font, 1)
	}
	if g.pageBuilding {
		g.pages[g.page] = append(g.pages[g.page], hdl)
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
	for _, h := range []uintptr{g.remote, g.path, g.drive, g.mode, g.readonly, g.startup, g.cacheChoice, g.accountList, g.filePath, g.fileList} {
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
	if g.accountList != 0 {
		g.syncAccounts(g.remoteNames, comboText(g.remote))
	}
}
func (g *gui) refresh() { g.refreshSelect(comboText(g.remote)) }
func (g *gui) refreshSelect(prev string) {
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
			g.remoteNames = rem
			g.refreshProfiles()
			if len(rem) == 0 {
				set(g.status, "尚无云账户。点新增云账户，选择网盘后按官方授权流程登录；名称自动生成。")
			} else {
				set(g.status, fmt.Sprintf("已读取 %d 个账号。选择账号即可检查连接、浏览文件或挂载。", len(rem)))
			}
		}
	})
}
func (g *gui) configure() {
	if g.transferQueue != nil && g.transferQueue.Busy() {
		say(g.win, Product, "传输尚未完成，暂不能修改账号配置。", 0x40)
		return
	}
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
	if g.transferQueue != nil && g.transferQueue.Busy() {
		say(g.win, Product, "传输尚未完成，请先等待传输队列结束。", 0x40)
		return
	}
	cache, _ := strconv.Atoi(comboText(g.cacheChoice))
	if cache < 1 {
		cache = 5
	}
	p := Profile{Remote: comboText(g.remote), Path: textOf(g.path), Drive: comboText(g.drive), Network: send(g.mode, cbGetSel, 0, 0) == 1, ReadOnly: send(g.readonly, bmCheck, 0, 0) == 1, CacheGiB: cache}
	if p.Remote == "" || p.Drive == "" {
		g.fail(fmt.Errorf("请选择云盘和可用盘符。"))
		return
	}
	if !p.ReadOnly {
		if say(g.win, "确认开启可写挂载", "可写挂载中的创建、修改、删除会同步到云盘。为避免延迟写回竞态，关闭文件时同步提交，低速网络下可能等待。请确认备份；Windows 资源管理器显示删除成功不等于云端确认；重要删除请用本程序文件浏览，删除后会核对远端。若挂载异常须人工核对；保留缓存，禁止强制退出。是否继续？", 0x34) != 6 {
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
	if say(g.win, "安全卸载", "请确认已关闭此盘符内的所有文件和资源管理器窗口；可写盘关闭文件时同步提交；如有写入错误先保留缓存并恢复网络，不得强制卸载。是否卸载 "+p.Drive+"？", 0x34) != 6 {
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
	if g.openList != nil && g.openList.Running() {
		say(g.win, Product, "独立 OpenList 正在运行。请完成其后台任务、安全卸载云盘，并在新增云账户→OpenList 管理中停止服务，再退出。", 0x40)
		return
	}
	if g.transferQueue != nil && g.transferQueue.Busy() {
		say(g.win, Product, "传输尚未完成，请等待队列空闲。", 0x40)
		return
	}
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
		case 0x14: // WM_ERASEBKGND
			if g.themeBrush != 0 {
				var rect winRect
				u32.NewProc("GetClientRect").Call(h, uintptr(unsafe.Pointer(&rect)))
				u32.NewProc("FillRect").Call(w, uintptr(unsafe.Pointer(&rect)), g.themeBrush)
				return 1
			}
		case 0x138, 0x133, 0x134: // static, edit, list control colors
			if brush := g.controlColor(m, w, l); brush != 0 {
				return brush
			}
		case 0x1A: // system settings changed
			if g.settings.Theme == "" {
				g.applyTheme()
			}
		case 0x113: // Local queue refresh and user-enabled recurring backup scheduler.
			g.scheduleBackup()
			g.refreshMountIssueButton()
			if g.page == 3 && g.transferQueue != nil && !g.busy {
				g.refreshTransfers()
			}
			return 0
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
			case idNavHome, idNavMount, idNavFiles, idNavTasks, idNavSettings:
				g.showPage(int(w&0xffff) - idNavHome)
			case idAccount:
				if (w>>16)&0xffff == 1 {
					g.accountSelected()
				}
			case idAccountTest:
				g.accountTest()
			case idReadFiles:
				g.readFiles(textOf(g.filePath))
			case idFileOpen:
				g.fileOpen()
			case idFileList:
				if (w>>16)&0xffff == 2 {
					g.fileOpen()
				}
			case idFileUp:
				g.fileUp()
			case idFileMount:
				if g.browseRemote != "" {
					combo(g.remote, g.remoteNames, g.browseRemote)
					set(g.path, g.browsePath)
					g.showPage(1)
				}
			case idStats:
				g.statsRefresh()
			case idUpload:
				g.uploadFile()
			case idUploadFolder:
				g.uploadFolder()
			case idDownload:
				g.downloadFile()
			case idNewFolder:
				g.folderPrompt()
			case idDeleteFile:
				g.deleteFile()
			case idTransferRefresh:
				g.refreshTransfers()
			case idClearTasks:
				g.clearCompleted()
			case idRetry:
				g.retryTransfer()
			case idBackup:
				g.backupDialog()
			case idLimits:
				g.limitsDialog()
			case idCancelTransfer:
				g.cancelTransfer()
			case idMountIssues:
				g.mountIssueDialog()
			case idProtocol:
				g.protocolDialog()
			case idCrossCopy:
				g.crossCopy()
			case idMoveFile:
				g.moveFile()
			case idTheme:
				if (w>>16)&0xffff == 1 {
					g.saveTheme()
				}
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
			case idBrowse:
				g.pickDirs(comboText(g.remote), textOf(g.path))
			case idLog:
				if len(g.logs) == 0 {
					say(h, Product, "尚无操作记录。", 0x40)
				} else {
					start := len(g.logs) - 15
					if start < 0 {
						start = 0
					}
					say(h, "最近操作记录（本次运行）", strings.Join(g.logs[start:], "\n"), 0x40)
				}
			case idRestore:
				g.configureRestore()
			case idUpdate:
				g.updateDialog()
			case idDAV:
				g.accountWizard()
			case idConfigure:
				g.manageRemotes()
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
				_ = openPath(filepath.Join(g.dir, "Help.html"))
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
	uiSelfTest := len(os.Args) > 1 && os.Args[1] == "--ui-self-test"
	mutexName := "Local\\CloudMount-GUI-v1"
	if uiSelfTest {
		mutexName = "Local\\CloudMount-GUI-Selftest"
	}
	mutex, _, mutexErr := kernel32.NewProc("CreateMutexW").Call(0, 0, ptr(mutexName))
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
	if uiSelfTest {
		var err error
		data, err = os.MkdirTemp("", "cloudmount-ui-test-")
		if err != nil {
			os.Exit(10)
		}
	}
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
	g.transferQueue = NewPersistentTransferQueue(g.engine, filepath.Join(data, "tasks.json"))
	g.openList = NewOpenListManager(filepath.Join(data, "openlist-managed"))
	g.openList.BundledArchive = filepath.Join(dir, OpenListBundledName)
	g.testMode = uiSelfTest
	g.accountStates = map[string]string{}
	g.settingsPath = filepath.Join(data, "preferences.json")
	var settingsErr error
	g.settings, settingsErr = loadSettings(g.settingsPath)
	if settingsErr != nil {
		g.settingsError = "原配置不可读取，已保留原文件。自动备份和恢复停用，请检查配置文件。"
	}
	g.engine.Limits = g.settings.Limits.effective()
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
	hwnd, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(class)), ptr(Product+"  v"+Version), wsOverlapped, 0x80000000, 0x80000000, g.px(1000), g.px(715), 0, 0, inst, 0)
	if hwnd == 0 {
		say(0, Product, "无法创建窗口。", 0x10)
		return
	}
	g.win = hwnd
	g.dashboard()
	if uiSelfTest {
		code := g.verifyDashboard()
		if code == 0 {
			code = g.verifyAccountWizard()
		}
		if code == 0 {
			code = g.verifyBackupUI()
		}
		if code == 0 {
			code = g.verifyMountIssueUI()
		}
		pDestroy.Call(hwnd)
		_ = os.RemoveAll(data)
		os.Exit(code)
	}
	u32.NewProc("SetTimer").Call(hwnd, 1, 2000, 0)
	pShow.Call(hwnd, 1)
	pUpdate.Call(hwnd)
	if g.settingsError != "" {
		set(g.status, g.settingsError)
	} else if bin == "" {
		set(g.status, "请按组件说明单独获取已校验的官方 rclone，再重启。")
	} else if len(os.Args) > 1 && os.Args[1] == "--login" && startupEnabled(exe) && len(g.settings.restores()) > 0 {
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
	if g.themeBrush != 0 {
		pDeleteObject.Call(g.themeBrush)
	}
	if g.themeControlBrush != 0 {
		pDeleteObject.Call(g.themeControlBrush)
	}
	_ = strings.Builder{} // no shell commands are built from user input
}

var davHwnd, davProvider, davName, davURL, davUser, davPass, davInfo, davStatus, davManage, davTest, davSave uintptr
var davRegistered, davBusy bool
var davEditName string
var davResults chan error
var davFingerprint string
var davOptions = []string{"OpenList 聚合云盘（独立服务）", "坚果云（官方 WebDAV）", "通用 HTTPS WebDAV"}

func currentPreset() DAVPreset {
	n := int32(send(davProvider, cbGetSel, 0, 0))
	if n < 0 || n > 2 {
		return DAVOpenList
	}
	return DAVPreset(n)
}
func davForm() (DAVPreset, string, string, string, string, error) {
	p := currentPreset()
	name := strings.TrimSpace(textOf(davName))
	url, err := normalizeDAV(p, textOf(davURL))
	if err == nil && !validName(name) {
		err = fmt.Errorf("请输入有效且唯一的云盘名称。")
	}
	return p, name, url, textOf(davUser), textOf(davPass), err
}
func fingerprint(p DAVPreset, endpoint, user, pass string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s\x00%s", p, endpoint, user, pass))))
}
func updateDAVForm(reset bool) {
	p := currentPreset()
	davFingerprint = ""
	if reset {
		set(davUser, "")
		set(davPass, "")
		switch p {
		case DAVOpenList:
			set(davURL, openListDefault)
			set(davName, "OpenList")
		case DAVNutstore:
			set(davURL, nutstoreDAV)
			set(davName, "坚果云")
		default:
			set(davURL, "https://")
			set(davName, "WebDAV")
		}
	}
	if davEditName != "" {
		set(davName, davEditName)
	} else if reset {
		token, _ := randomSecret()
		if len(token) >= 8 {
			set(davName, textOf(davName)+"-"+token[:8])
		}
	}
	pEnable.Call(davName, 0)
	switch p {
	case DAVOpenList:
		set(davInfo, "先独立启动 OpenList，在其后台按官方方式添加云盘、分配用户 WebDAV 读取权限。填写 OpenList 用户账户，不是储存网盘账户；自动补 /dav/。")
		pEnable.Call(davManage, 1)
		pEnable.Call(davURL, 1)
	case DAVNutstore:
		set(davInfo, "坚果云官方固定地址。用户名为坚果云账户；密码必须是第三方应用密码，不是登录密码。")
		pEnable.Call(davManage, 0)
		pEnable.Call(davURL, 0)
	default:
		set(davInfo, "填写服务商正式授权的 HTTPS WebDAV 地址。不得使用不明 Cookie、Token 或私有登录接口。")
		pEnable.Call(davManage, 0)
		pEnable.Call(davURL, 1)
	}
	set(davStatus, "先测试连接；成功仅确认根目录可读，不代表可写。")
}
func (g *gui) davDialog() { g.davDialogEdit("", DAVMeta{Preset: DAVOpenList}) }
func (g *gui) davDialogEdit(name string, meta DAVMeta) {
	if g.transferQueue != nil && g.transferQueue.Busy() {
		say(g.win, Product, "传输尚未完成，暂不能修改账号配置。", 0x40)
		return
	}
	if len(g.engine.Profiles()) > 0 {
		say(g.win, Product, "请先安全卸载当前盘符再修改配置。", 0x30)
		return
	}
	if meta.Preset < DAVOpenList || meta.Preset > DAVGeneric {
		meta.Preset = DAVGeneric
	}
	cname := u("CloudMountDAVDialog")
	if !davRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(davProc), Instance: g.inst, Background: 16, Class: cname}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		davRegistered = true
	}
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cname)), ptr("云盘连接向导 · OpenList / WebDAV"), wsOverlapped, 0x80000000, 0x80000000, g.px(720), g.px(490), g.win, 0, g.inst, 0)
	if w == 0 {
		return
	}
	davHwnd = w
	davEditName = name
	davBusy = false
	davResults = make(chan error, 1)
	parent := g.win
	g.win = w
	g.label("服务类型", 20, 18, 130, 25)
	davProvider = g.control("COMBOBOX", "", 0x3|wsTabstop, 160, 14, 520, 150, 300)
	combo(davProvider, davOptions, davOptions[int(meta.Preset)])
	davInfo = g.label("", 20, 60, 660, 62)
	g.label("账户名称（自动）", 20, 132, 125, 27)
	davName = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 160, 129, 520, 30, 301)
	g.label("服务地址", 20, 176, 125, 27)
	davURL = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 160, 173, 520, 30, 302)
	g.label("授权用户名", 20, 220, 125, 27)
	davUser = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 160, 217, 520, 30, 303)
	g.label("授权密码", 20, 264, 125, 27)
	davPass = g.control("EDIT", "", wsBorder|wsTabstop|0x80|0x20, 160, 261, 520, 30, 304)
	davStatus = g.label("", 20, 304, 660, 45)
	davManage = g.control("BUTTON", "打开 OpenList 管理页", wsTabstop, 20, 356, 185, 38, 403)
	g.control("BUTTON", "官方文档", wsTabstop, 214, 356, 105, 38, 404)
	davTest = g.control("BUTTON", "测试连接", wsTabstop, 331, 356, 105, 38, 405)
	davSave = g.control("BUTTON", "保存配置", wsTabstop, 447, 356, 110, 38, 401)
	g.control("BUTTON", "取消", wsTabstop, 568, 356, 105, 38, 402)
	updateDAVForm(true)
	if meta.Endpoint != "" {
		set(davURL, meta.Endpoint)
	}
	pEnable.Call(davName, 0)
	if name != "" {
		set(davName, name)
		pEnable.Call(davName, 0)
		if meta.Endpoint != "" {
			set(davURL, meta.Endpoint)
		}
	}
	g.win = parent
	pEnable.Call(parent, 0)
	if !g.testMode {
		pShow.Call(w, 1)
		pUpdate.Call(w)
	}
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
func davSetBusy(b bool) {
	davBusy = b
	v := uintptr(1)
	if b {
		v = 0
	}
	for _, h := range []uintptr{davProvider, davName, davURL, davUser, davPass, davTest, davSave, davManage} {
		pEnable.Call(h, v)
	}
	if !b {
		pEnable.Call(davName, 0)
		if currentPreset() == DAVNutstore {
			pEnable.Call(davURL, 0)
		}
		if currentPreset() != DAVOpenList {
			pEnable.Call(davManage, 0)
		}
	}
}
func davProc(h, m, w, l uintptr) uintptr {
	g := app
	if m == wmClose {
		if davBusy {
			return 0
		}
		davClose()
		return 0
	}
	if m == wmApp {
		err := <-davResults
		davSetBusy(false)
		if err != nil {
			davFingerprint = ""
			set(davStatus, "未通过："+err.Error())
		} else {
			p, _, u, user, pass, _ := davForm()
			davFingerprint = fingerprint(p, u, user, pass)
			set(davStatus, "连接通过：WebDAV 根目录可读。写权限仍须服务端授权。")
		}
		return 0
	}
	if m == wmCommand {
		if davBusy {
			return 0
		}
		switch w & 0xffff {
		case 300:
			if (w>>16)&0xffff == 1 {
				updateDAVForm(true)
			}
			return 0
		case 402:
			davClose()
			return 0
		case 403:
			url, err := openListManagement(textOf(davURL))
			if err != nil {
				say(h, Product, err.Error(), 0x30)
			} else {
				_ = openPath(url)
			}
			return 0
		case 404:
			_ = openPath(davHelp(currentPreset()))
			return 0
		case 405:
			p, _, endpoint, user, pass, err := davForm()
			if err != nil {
				say(h, Product, err.Error(), 0x30)
				return 0
			}
			if say(h, "只读连接检测", "仅向此服务器发送 Depth:0 WebDAV 请求：\n"+endpoint+"\n不列出文件或写入，不跟随跳转。继续？", 0x34) != 6 {
				return 0
			}
			davSetBusy(true)
			set(davStatus, "正在检测服务器及只读权限…")
			go func() {
				ctx, c := context.WithTimeout(context.Background(), 12*time.Second)
				defer c()
				davResults <- testDAV(ctx, p, endpoint, user, pass)
				pPost.Call(h, wmApp, 0, 0)
			}()
			return 0
		case 401:
			p, name, endpoint, user, pass, err := davForm()
			if err != nil {
				say(h, Product, err.Error(), 0x30)
				return 0
			}
			testState := "连接检测已通过。"
			if davFingerprint != fingerprint(p, endpoint, user, pass) {
				testState = "当前配置尚未通过检测（保存不代表可连接）。"
			}
			replace := davEditName != ""
			if say(h, Product, testState+"\n凭据仅保存在本机 rclone 配置；默认只读。确认保存？", 0x34) != 6 {
				return 0
			}
			davClose()
			g.task("正在保存授权配置…", func() func() {
				ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
				defer c()
				err := g.engine.ConfigureDAV(ctx, p, name, endpoint, user, pass, replace)
				return func() {
					if err != nil {
						g.fail(err)
						return
					}
					if g.settings.DAV == nil {
						g.settings.DAV = map[string]DAVMeta{}
					}
					g.settings.DAV[name] = DAVMeta{Preset: p, Endpoint: endpoint}
					if err := saveSettings(g.settingsPath, g.settings); err != nil {
						say(g.win, Product, "云盘配置已保存；辅助编辑记录保存失败，可通过高级配置管理。", 0x30)
					}
					send(g.readonly, bmSetCheck, 1, 0)
					g.refreshSelect(name)
				}
			})
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}

var manageHwnd, manageList uintptr
var manageNames []string
var manageRegistered bool

func (g *gui) manageRemotes() {
	if g.transferQueue != nil && g.transferQueue.Busy() {
		say(g.win, Product, "传输尚未完成，暂不能修改账号配置。", 0x40)
		return
	}
	g.task("正在读取云盘配置列表…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 15*time.Second)
		defer c()
		rs, err := g.engine.Remotes(ctx)
		return func() {
			if err != nil {
				g.fail(err)
				return
			}
			g.manageDialog(rs)
		}
	})
}
func (g *gui) manageDialog(rs []string) {
	cname := u("CloudMountManageDialog")
	if !manageRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(manageProc), Instance: g.inst, Background: 16, Class: cname}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		manageRegistered = true
	}
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cname)), ptr("已配置云盘管理"), wsOverlapped, 0x80000000, 0x80000000, g.px(660), g.px(380), g.win, 0, g.inst, 0)
	if w == 0 {
		return
	}
	manageHwnd = w
	manageNames = rs
	parent := g.win
	g.win = w
	g.label("这里只管理本机授权配置，不删除云端文件。", 22, 16, 610, 30)
	manageList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x100, 22, 52, 610, 170, 510)
	for _, n := range rs {
		send(manageList, lbAdd, 0, ptr(n))
	}
	if len(rs) > 0 {
		send(manageList, lbSetSel, 0, 0)
	}
	g.control("BUTTON", "新增", wsTabstop, 22, 238, 100, 36, 511)
	g.control("BUTTON", "编辑", wsTabstop, 130, 238, 100, 36, 512)
	g.control("BUTTON", "测试连接", wsTabstop, 238, 238, 115, 36, 513)
	g.control("BUTTON", "删除本机配置", wsTabstop, 361, 238, 145, 36, 514)
	g.control("BUTTON", "关闭", wsTabstop, 514, 238, 118, 36, 515)
	g.control("BUTTON", "高级 rclone 配置", wsTabstop, 22, 285, 195, 35, 516)
	g.win = parent
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func manageClose() {
	g := app
	w := manageHwnd
	manageHwnd = 0
	pEnable.Call(g.win, 1)
	pDestroy.Call(w)
	u32.NewProc("SetForegroundWindow").Call(g.win)
}
func manageProc(h, m, w, l uintptr) uintptr {
	g := app
	if m == wmClose {
		manageClose()
		return 0
	}
	if m == wmCommand {
		id := w & 0xffff
		if id == 515 {
			manageClose()
			return 0
		}
		if id == 511 {
			manageClose()
			g.davDialog()
			return 0
		}
		if id == 516 {
			manageClose()
			g.configure()
			return 0
		}
		if id == 512 || id == 513 || id == 514 {
			k := int32(send(manageList, lbGetSel, 0, 0))
			if k < 0 || int(k) >= len(manageNames) {
				say(h, Product, "请选择一个云盘。", 0x30)
				return 0
			}
			name := manageNames[k]
			if id == 512 {
				if meta, ok := g.settings.DAV[name]; ok {
					manageClose()
					g.davDialogEdit(name, meta)
				} else {
					say(h, Product, "此旧版或其他类型配置请使用高级 rclone 配置编辑；不会读取或显示已有凭据。", 0x40)
				}
				return 0
			}
			if id == 513 {
				manageClose()
				g.task("正在检查云盘根目录…", func() func() {
					ctx, c := context.WithTimeout(context.Background(), 25*time.Second)
					defer c()
					err := g.engine.TestSavedRemote(ctx, name)
					return func() {
						if err != nil {
							g.fail(err)
						} else {
							set(g.status, "服务器根目录状态查询成功；不代表已授权写入。")
							say(g.win, Product, "根目录状态查询成功；未列出文件或写入。", 0x40)
						}
					}
				})
				return 0
			}
			if len(g.engine.Profiles()) > 0 {
				say(h, Product, "先安全卸载所有挂载再删除配置。", 0x30)
				return 0
			}
			if say(h, "删除本机配置？", "删除本机 rclone 中的 "+name+" 授权配置，不删除任何云端文件。此本机授权下次需要重新配置。确认删除？", 0x34) != 6 {
				return 0
			}
			manageClose()
			g.task("正在删除本机配置…", func() func() {
				ctx, c := context.WithTimeout(context.Background(), 20*time.Second)
				defer c()
				err := g.engine.DeleteRemote(ctx, name)
				return func() {
					if err != nil {
						g.fail(err)
						return
					}
					delete(g.settings.DAV, name)
					saved := []Profile{}
					for _, p := range g.settings.AutoMounts {
						if p.Remote != name {
							saved = append(saved, p)
						}
					}
					g.settings.AutoMounts = saved
					if g.settings.AutoMount != nil && g.settings.AutoMount.Remote == name {
						g.settings.AutoMount = nil
					}
					if e := saveSettings(g.settingsPath, g.settings); e != nil {
						g.fail(e)
					}
					g.showRestore()
					g.refresh()
				}
			})
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
func (g *gui) showRestore() {
	p := g.settings.restores()
	set(g.restoreButton, fmt.Sprintf("登录恢复：%d 个只读挂载（点击管理）", len(p)))
}
func (g *gui) configureRestore() {
	saved := g.settings.restores()
	p, ok := g.chosen()
	if len(saved) > 0 {
		var lines []string
		for _, v := range saved {
			lines = append(lines, v.Drive+" "+v.Remote+":"+v.Path)
		}
		r := say(g.win, "登录恢复管理", "现有只读恢复：\n"+strings.Join(lines, "\n")+"\n\n是：保存盘符页当前选中的只读挂载；否：清空全部（需再次确认）；取消：保持原状。", 0x33)
		if r == 7 {
			if say(g.win, "确认取消全部恢复", "仅取消登录恢复，不卸载当前挂载。继续？", 0x34) != 6 {
				return
			}
			n := g.settings
			n.AutoMount = nil
			n.AutoMounts = nil
			if err := saveSettings(g.settingsPath, n); err != nil {
				g.fail(err)
				return
			}
			g.settings = n
			g.showRestore()
			return
		}
		if r != 6 {
			return
		}
	}
	if !startupEnabled(g.exe) || !ok || !occupied(p.Drive) || !p.ReadOnly {
		say(g.win, Product, "先开启登录启动，在盘符页成功挂载并选中只读盘符。", 0x30)
		return
	}
	if say(g.win, "确认添加只读恢复", "今后登录尝试恢复 "+p.Drive+" "+p.Remote+":"+p.Path+"，盘符冲突会跳过。继续？", 0x34) != 6 {
		return
	}
	n := g.settings
	n.AutoMount = nil
	n.AutoMounts = []Profile{}
	for _, v := range saved {
		if v.Drive != p.Drive {
			n.AutoMounts = append(n.AutoMounts, v)
		}
	}
	n.AutoMounts = append(n.AutoMounts, p)
	if err := saveSettings(g.settingsPath, n); err != nil {
		g.fail(err)
		return
	}
	g.settings = n
	g.showRestore()
}
func (g *gui) restoreLogin() {
	saved := g.settings.restores()
	if len(saved) == 0 || !driverPresent() {
		g.refresh()
		return
	}
	g.task("正在逐项恢复已授权的只读盘符…", func() func() {
		good := 0
		var failed []string
		for _, p := range saved {
			ctx, c := context.WithTimeout(context.Background(), 90*time.Second)
			err := g.engine.Mount(ctx, p)
			c()
			if err != nil {
				failed = append(failed, p.Drive)
			} else {
				good++
			}
		}
		return func() {
			g.refreshProfiles()
			set(g.status, fmt.Sprintf("恢复成功 %d 个；失败/冲突 %s。", good, strings.Join(failed, ",")))
			g.refresh()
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

var browseRegistered bool
var browseHwnd, browseList uintptr
var browseNames []string
var browseRemote, browsePath string

func (g *gui) pickDirs(name, path string) {
	if name == "" {
		say(g.win, Product, "先选择已配置的云盘。", 0x30)
		return
	}
	norm, err := normalizeRemotePath(path)
	if err != nil {
		g.fail(err)
		return
	}
	g.task("正在读取云盘目录…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 25*time.Second)
		defer c()
		dirs, err := g.engine.BrowseDirs(ctx, name, norm)
		return func() {
			if err != nil {
				g.fail(err)
				return
			}
			g.browseDialog(name, norm, dirs)
		}
	})
}
func (g *gui) browseDialog(name, path string, dirs []string) {
	cname := u("CloudMountBrowseDialog")
	if !browseRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(browseProc), Instance: g.inst, Background: 16, Class: cname}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		browseRegistered = true
	}
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cname)), ptr("选择挂载目录（只读浏览）"), wsOverlapped, 0x80000000, 0x80000000, g.px(670), g.px(420), g.win, 0, g.inst, 0)
	if w == 0 {
		return
	}
	browseHwnd = w
	browseRemote = name
	browsePath = path
	browseNames = dirs
	parent := g.win
	g.win = w
	g.label("当前目录："+name+":/"+path, 22, 14, 620, 42)
	browseList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x100, 22, 60, 620, 230, 520)
	for _, d := range dirs {
		send(browseList, lbAdd, 0, ptr(d))
	}
	if len(dirs) > 0 {
		send(browseList, lbSetSel, 0, 0)
	}
	g.control("BUTTON", "打开所选目录", wsTabstop, 22, 308, 150, 38, 521)
	g.control("BUTTON", "上一级", wsTabstop, 182, 308, 110, 38, 522)
	g.control("BUTTON", "选择当前目录", wsTabstop, 302, 308, 185, 38, 523)
	g.control("BUTTON", "取消", wsTabstop, 500, 308, 142, 38, 524)
	g.win = parent
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func browseClose() {
	g := app
	w := browseHwnd
	browseHwnd = 0
	pEnable.Call(g.win, 1)
	pDestroy.Call(w)
	u32.NewProc("SetForegroundWindow").Call(g.win)
}
func browseProc(h, m, w, l uintptr) uintptr {
	g := app
	if m == wmClose {
		browseClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 524:
			browseClose()
			return 0
		case 523:
			path := browsePath
			browseClose()
			set(g.path, path)
			set(g.status, "已选择挂载目录。请核对盘符及只读模式，再挂载。")
			return 0
		case 522:
			if browsePath == "" {
				return 0
			}
			parts := strings.Split(browsePath, "/")
			path := strings.Join(parts[:len(parts)-1], "/")
			name := browseRemote
			browseClose()
			g.pickDirs(name, path)
			return 0
		case 521:
			i := int32(send(browseList, lbGetSel, 0, 0))
			if i < 0 || int(i) >= len(browseNames) {
				return 0
			}
			path := browseNames[i]
			if browsePath != "" {
				path = browsePath + "/" + path
			}
			name := browseRemote
			browseClose()
			g.pickDirs(name, path)
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
