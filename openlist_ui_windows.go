//go:build windows

package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

var olWin, olState, olPass, olDownload, olImport, olStart, olStop, olAdmin, olConnect, olClose uintptr
var olRegistered, olBusy bool
var olProvider *gatewayProvider
var olPasswordLabel uintptr
var olResult chan error
var olCancel context.CancelFunc
var olProgress atomic.Int64

func (g *gui) openListDialog() { g.openListDialogFor(nil) }
func (g *gui) openListDialogFor(provider *gatewayProvider) {
	olProvider = provider
	if g.openList == nil {
		return
	}
	cls := u("CloudMountOpenListManager")
	if !olRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(olProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		olRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("国内云盘聚合 · 独立 OpenList 管理"), wsOverlapped, 0x80000000, 0x80000000, g.px(760), g.px(495), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	olWin = w
	olResult = make(chan error, 1)
	olBusy = false
	olProgress.Store(0)
	g.win = w
	title := "1. 校验内置组件   2. 本机启动   3. 打开管理页授权   4. 连接云盘"
	if provider != nil {
		title = provider.Label + " · 正规开放平台配置： " + provider.Driver
	}
	g.label(title, 20, 18, 710, 50)
	olState = g.label("", 20, 78, 710, 75)
	olDownload = g.control("BUTTON", "获取官方组件（约60 MB）", wsTabstop, 20, 155, 335, 43, 860)
	olImport = g.control("BUTTON", "导入已下载官方 ZIP", wsTabstop, 370, 155, 340, 43, 861)
	olPasswordLabel = g.label("首次管理密码（账号 admin，至少12字符；请自行保管）", 20, 218, 710, 28)
	olPass = g.control("EDIT", "", wsBorder|wsTabstop|0x80|0x20, 20, 249, 710, 34, 862)
	olStart = g.control("BUTTON", "启动本机服务", wsTabstop, 20, 300, 170, 43, 863)
	olStop = g.control("BUTTON", "停止服务", wsTabstop, 200, 300, 145, 43, 864)
	olAdmin = g.control("BUTTON", "打开官方管理页", wsTabstop, 355, 300, 185, 43, 865)
	olConnect = g.control("BUTTON", "连接已授权网盘", wsTabstop, 550, 300, 180, 43, 866)
	g.control("BUTTON", "连接已有其他网关", wsTabstop, 20, 361, 220, 43, 867)
	g.control("BUTTON", "官方使用说明", wsTabstop, 255, 361, 205, 43, 868)
	olClose = g.control("BUTTON", "关闭", wsTabstop, 480, 361, 250, 43, 869)
	g.win = parent
	pEnable.Call(parent, 0)
	olRefresh()
	if !g.testMode && g.openList.hasBundled() && !g.openList.verified() {
		olTask("正在校验并解包内置 OpenList v4.2.10（无需下载）…", func(context.Context) error { return g.openList.PrepareBundled() })
	}
	u32.NewProc("SetTimer").Call(w, 1, 1000, 0)
	if !g.testMode {
		pShow.Call(w, 1)
		pUpdate.Call(w)
	}
}
func olRefresh() {
	m := app.openList
	verified := m.verified()
	running := m.Running()
	state := "轻量源码版：尚无独立官方组件。"
	if m.hasBundled() {
		state = "离线版包含官方 " + OpenListVersion + "，待校验解包。"
	}
	if verified {
		state = "官方 " + OpenListVersion + " 已校验；仅在本机回环运行。"
	}
	if running {
		state = "服务运行中 · " + m.URL() + "；请打开管理页，按服务商规则自行添加已授权网盘。"
	}
	if running && olProvider != nil {
		state = "请打开管理页，选择 " + olProvider.Driver + " 并按官方说明授权；完成后输入本机管理密码，点击连接已授权网盘。"
	}
	set(olState, state)
	if running && olProvider != nil {
		set(olPasswordLabel, "本机 OpenList admin 管理密码（不是云盘密码）")
	} else {
		set(olPasswordLabel, "首次管理密码（账号 admin，至少12字符；请自行保管）")
	}
	for _, h := range []uintptr{olDownload, olImport, olStart, olStop, olAdmin, olConnect, olPass} {
		pEnable.Call(h, 0)
	}
	if olBusy {
		return
	}
	if !running {
		if !verified {
			pEnable.Call(olDownload, 1)
			pEnable.Call(olImport, 1)
		}
		if verified {
			pEnable.Call(olStart, 1)
			if m.needsInitialPassword() {
				pEnable.Call(olPass, 1)
			}
		}
	} else {
		pEnable.Call(olStop, 1)
		pEnable.Call(olAdmin, 1)
		pEnable.Call(olConnect, 1)
		if olProvider != nil {
			pEnable.Call(olPass, 1)
		}
	}
}
func olTask(label string, fn func(context.Context) error) {
	if olBusy {
		return
	}
	olBusy = true
	olProgress.Store(0)
	olRefresh()
	set(olState, label)
	ctx, c := context.WithTimeout(context.Background(), 6*time.Minute)
	olCancel = c
	go func() { defer c(); olResult <- fn(ctx); pPost.Call(olWin, wmApp, 0, 0) }()
}
func olCloseDialog() {
	if olBusy {
		if olCancel != nil {
			olCancel()
		}
		set(olState, "正在取消，请等待当前操作停止…")
		return
	}
	set(olPass, "")
	pEnable.Call(app.win, 1)
	pDestroy.Call(olWin)
	olWin = 0
}
func olProc(h, m, w, l uintptr) uintptr {
	manager := app.openList
	if m == wmClose {
		olCloseDialog()
		return 0
	}
	if m == 0x113 {
		if olBusy && olProgress.Load() > 0 {
			set(olState, fmt.Sprintf("正在获取并校验独立 OpenList：%.0f%%", 100*float64(olProgress.Load())/float64(openListArchiveSize)))
		}
		return 0
	}
	if m == wmApp {
		e := <-olResult
		olBusy = false
		olProgress.Store(0)
		set(olPass, "")
		olRefresh()
		if e != nil {
			set(olState, e.Error())
			say(h, Product, e.Error(), 0x30)
		}
		return 0
	}
	if m == wmCommand {
		if olBusy {
			return 0
		}
		switch w & 0xffff {
		case 860:
			if manager.hasBundled() {
				olTask("正在校验内置 OpenList…", func(context.Context) error { return manager.PrepareBundled() })
				return 0
			}
			if say(h, "获取官方 OpenList", "从 OpenList 官方 GitHub 发行页下载固定 v4.2.10 Windows x64 ZIP（约60MB），校验官方 SHA256 后独立安装；不会自动启动、登录或分发。继续？", 0x34) == 6 {
				olTask("正在从官方来源下载并校验…", func(ctx context.Context) error {
					return DownloadOpenList(ctx, manager.Binary, func(n, total int64) { olProgress.Store(n) })
				})
			}
			return 0
		case 861:
			local := app.chooseFile(false, "")
			if local != "" {
				olTask("正在核验所选官方 ZIP…", func(context.Context) error { return InstallOpenListArchive(local, manager.Binary) })
			}
			return 0
		case 863:
			password := textOf(olPass)
			if manager.needsInitialPassword() && len(password) < 12 {
				say(h, Product, "请先输入至少12字符的本机管理密码。", 0x30)
				return 0
			}
			set(olPass, "")
			olTask("正在启动仅本机回环的独立服务…", func(ctx context.Context) error { return manager.Start(ctx, password) })
			return 0
		case 864:
			if app.transferQueue.Busy() || len(app.engine.Profiles()) > 0 {
				say(h, Product, "请先等待传输并安全卸载所有盘符。", 0x30)
				return 0
			}
			if say(h, "停止服务", "请确认 OpenList 管理页没有正在执行的上传/转存/下载等后台任务。Windows 停止独立进程可能中断未完成任务。继续？", 0x34) == 6 {
				olTask("正在停止独立服务…", manager.Stop)
			}
			return 0
		case 865:
			if manager.Running() {
				_ = openPath(manager.URL() + "/@manage")
				if olProvider != nil {
					say(h, olProvider.Label, olProvider.Description+"\n请在管理页的存储栏目添加 "+olProvider.Driver+"，保存成功后返回本窗口。", 0x40)
				}
			}
			return 0
		case 866:
			if manager.Running() {
				if olProvider != nil {
					pw := textOf(olPass)
					p := *olProvider
					if pw == "" {
						say(h, Product, "请输入本机 OpenList 管理密码，而非云盘密码。", 0x30)
						return 0
					}
					if say(h, Product, "仅在本机独立 OpenList 校验管理密码、读取已授权储存目录。选中的目录将保存为独立云账户（默认只读）；本机管理凭据由 rclone 本机配置保护，勿共享配置文件。继续？", 0x34) != 6 {
						return 0
					}
					olCloseDialog()
					app.connectManagedStorage(p, pw)
					return 0
				}
				endpoint := manager.URL()
				olCloseDialog()
				app.davDialogEdit("", DAVMeta{Preset: DAVOpenList, Endpoint: endpoint})
			}
			return 0
		case 867:
			olCloseDialog()
			app.davDialogEdit("", DAVMeta{Preset: DAVOpenList})
			return 0
		case 868:
			if olProvider != nil && olProvider.Guide != "" {
				_ = openPath(olProvider.Guide)
			} else {
				_ = openPath("https://doc.oplist.org/guide/installation/manual")
			}
			return 0
		case 869:
			olCloseDialog()
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
