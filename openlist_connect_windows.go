//go:build windows

package main

import (
	"context"
	"syscall"
	"time"
	"unsafe"
)

var storageWin, storageList uintptr
var storageRegistered bool
var storageChoices []gatewayStorage
var storageProvider gatewayProvider
var storagePassword string

func (g *gui) connectManagedStorage(p gatewayProvider, pw string) {
	g.task("正在读取该服务已合法授权的储存…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 35*time.Second)
		defer c()
		choices, e := g.openList.authorizedStorages(ctx, p, pw)
		return func() {
			if e != nil {
				g.fail(e)
				g.openListDialogFor(&p)
				return
			}
			g.chooseManagedStorage(p, pw, choices)
		}
	})
}
func (g *gui) chooseManagedStorage(p gatewayProvider, pw string, choices []gatewayStorage) {
	cls := u("CloudMountManagedStorage")
	if !storageRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(storageProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		storageRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("连接 "+p.Label), wsOverlapped, 0x80000000, 0x80000000, g.px(680), g.px(360), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	storageWin = w
	storageChoices = choices
	storagePassword = pw
	storageProvider = p
	g.win = w
	g.label("请选择已合法授权的云盘目录；自动命名、自动连接，不需输入地址。", 20, 18, 630, 56)
	storageList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 20, 80, 630, 150, 880)
	for _, s := range choices {
		send(storageList, lbAdd, 0, ptr(s.MountPath))
	}
	send(storageList, lbSetSel, 0, 0)
	g.control("BUTTON", "连接并建议盘符", wsTabstop, 20, 245, 275, 40, 881)
	g.control("BUTTON", "取消", wsTabstop, 315, 245, 275, 40, 882)
	g.win = parent
	pEnable.Call(parent, 0)
	if !g.testMode {
		pShow.Call(w, 1)
		pUpdate.Call(w)
	}
}
func storageClose() {
	storagePassword = ""
	storageChoices = nil
	pEnable.Call(app.win, 1)
	pDestroy.Call(storageWin)
	storageWin = 0
}
func storageProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		storageClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 882:
			storageClose()
			return 0
		case 881:
			i := int32(send(storageList, lbGetSel, 0, 0))
			if i < 0 || int(i) >= len(storageChoices) {
				return 0
			}
			choice, p, pw := storageChoices[i], storageProvider, storagePassword
			storageClose()
			app.task("正在自动连接已授权云盘…", func() func() {
				ctx, c := context.WithTimeout(context.Background(), 35*time.Second)
				defer c()
				endpoint, e := providerStorageEndpoint(app.openList, choice.MountPath)
				if e == nil {
					e = testDAV(ctx, DAVOpenList, endpoint, "admin", pw)
				}
				token, _ := randomSecret()
				name := ""
				if len(token) >= 12 {
					name = p.Prefix + "-" + token[:12]
				} else {
					e = context.Canceled
				}
				if e == nil {
					e = app.engine.ConfigureDAV(ctx, DAVOpenList, name, endpoint, "admin", pw, false)
				}
				return func() {
					if e != nil {
						app.fail(e)
						return
					}
					if app.settings.DAV == nil {
						app.settings.DAV = map[string]DAVMeta{}
					}
					app.settings.DAV[name] = DAVMeta{Preset: DAVOpenList, Endpoint: endpoint}
					if err := saveSettings(app.settingsPath, app.settings); err != nil {
						say(app.win, Product, "云盘已连接，但辅助配置保存失败。请保留并检查原配置。", 0x30)
					}
					app.refreshSelect(name)
					app.showPage(1)
					set(app.path, "")
					send(app.readonly, bmSetCheck, 1, 0)
					app.refreshDrives()
					say(app.win, "连接成功", p.Label+" 已自动创建，所选目录的只读检查通过。请选择盘符后挂载。", 0x40)
				}
			})
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
