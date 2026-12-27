//go:build windows

package main

import (
	"context"
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

var wizardWindow, wizardList, wizardInfo uintptr
var wizardRegistered bool
var wizardOptions = []string{"OpenList 聚合（国内网盘已授权网关）", "Microsoft OneDrive · 官方 OAuth", "Google Drive · 官方 OAuth", "Dropbox · 官方 OAuth", "坚果云 · 官方 WebDAV 应用密码", "通用 HTTPS WebDAV", "SMB / S3 或其他官方 rclone 后端"}

func (g *gui) accountWizard() {
	if g.transferQueue.Busy() || len(g.engine.Profiles()) > 0 {
		say(g.win, Product, "先完成传输并安全卸载挂载盘。", 0x40)
		return
	}
	if g.engine.Binary == "" {
		say(g.win, Product, "先按组件安装指引单独获取已验证官方 rclone。", 0x40)
		return
	}
	cls := u("CloudMountAccountWizard")
	if !wizardRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(wizardProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		wizardRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("新增云账户 · 选择服务及正规授权方式"), wsOverlapped, 0x80000000, 0x80000000, g.px(760), g.px(500), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	wizardWindow = w
	g.win = w
	g.label("选择你的云盘服务，下一步使用其正规的授权方式。", 20, 18, 710, 34)
	wizardList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 20, 65, 710, 210, 840)
	for _, v := range wizardOptions {
		send(wizardList, lbAdd, 0, ptr(v))
	}
	send(wizardList, lbSetSel, 0, 0)
	wizardInfo = g.label("", 20, 290, 710, 76)
	g.control("BUTTON", "下一步", wsTabstop, 20, 380, 170, 40, 841)
	g.control("BUTTON", "OpenList 官方安装", wsTabstop, 200, 380, 240, 40, 842)
	g.control("BUTTON", "取消", wsTabstop, 450, 380, 170, 40, 843)
	g.win = parent
	wizardDescribe()
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func wizardDescribe() {
	i := int32(send(wizardList, lbGetSel, 0, 0))
	switch i {
	case 0:
		set(wizardInfo, "国内服务（如夸克、迅雷、UC、百度、光鸭）并非本工具直接登录。仅连接你已获得服务商授权、独立配置的 OpenList 网关，默认本机地址。")
	case 1, 2, 3:
		set(wizardInfo, "启动官方 rclone 对应后端授权流程；由你在服务商浏览器页面登录批准。不会读取浏览器 Cookie、密码或令牌，也不会代你批准登录。")
	case 4:
		set(wizardInfo, "使用坚果云的第三方应用密码；不是常规登录密码。")
	case 5:
		set(wizardInfo, "填写服务商正式授权的 HTTPS WebDAV 地址。")
	default:
		set(wizardInfo, "配置 SMB 或兼容 S3；更多官方后端可打开 rclone 官方交互配置。")
	}
}
func wizardClose() { pEnable.Call(app.win, 1); pDestroy.Call(wizardWindow); wizardWindow = 0 }
func wizardProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		wizardClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 840:
			if (w>>16)&0xffff == 1 {
				wizardDescribe()
			}
			return 0
		case 843:
			wizardClose()
			return 0
		case 842:
			_ = openPath("https://openlistteam.github.io/OpenList-Docs/guide/installation/desktop")
			return 0
		case 841:
			i := int32(send(wizardList, lbGetSel, 0, 0))
			if i < 0 || i >= int32(len(wizardOptions)) {
				return 0
			}
			wizardClose()
			switch i {
			case 0:
				app.davDialogEdit("", DAVMeta{Preset: DAVOpenList})
			case 4:
				app.davDialogEdit("", DAVMeta{Preset: DAVNutstore})
			case 5:
				app.davDialogEdit("", DAVMeta{Preset: DAVGeneric})
			case 6:
				app.protocolDialog()
			default:
				kind := map[int32]string{1: "onedrive", 2: "drive", 3: "dropbox"}[i]
				app.oauthProvider(kind, wizardOptions[i])
			}
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
func (g *gui) oauthProvider(kind, label string) {
	g.textPrompt("新增授权账户", "为此 "+label+" 账户输入唯一配置名：", func(name string) {
		if !validName(name) {
			g.fail(fmt.Errorf("请输入有效配置名。"))
			return
		}
		for _, n := range g.remoteNames {
			if n == name {
				g.fail(fmt.Errorf("配置名已存在，不覆盖。"))
				return
			}
		}
		if say(g.win, "官方账号授权", "启动官方 rclone "+kind+" 配置命令。按窗口提示自行完成服务商授权；程序不会读取浏览器 Cookie。继续？", 0x34) != 6 {
			return
		}
		g.task("请在官方授权配置窗口完成登录…", func() func() {
			ctx, c := context.WithTimeout(context.Background(), 15*time.Second)
			defer c()
			remotes, err := g.engine.Remotes(ctx)
			if err != nil {
				return func() { g.fail(err) }
			}
			for _, n := range remotes {
				if n == name {
					return func() { g.fail(fmt.Errorf("配置名已存在。")) }
				}
			}
			if err = g.engine.Close(ctx); err != nil {
				return func() { g.fail(err) }
			}
			err = runProviderConsole(g.engine.Binary, g.engine.Config, name, kind)
			return func() {
				if err != nil {
					set(g.status, "授权未确认。请检查配置结果。")
				}
				g.refreshSelect(name)
			}
		})
	})
}
