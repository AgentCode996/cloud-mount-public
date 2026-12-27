//go:build windows

package main

import (
	"context"
	"syscall"
	"time"
	"unsafe"
)

var protoWin, protoKind, protoName, protoEndpoint, protoUser, protoSecret, protoRegion, protoInfo uintptr
var protoReg bool

func (g *gui) protocolDialog() {
	if g.transferQueue.Busy() || len(g.engine.Profiles()) > 0 {
		say(g.win, Product, "先等待传输完成及安全卸载挂载盘。", 0x40)
		return
	}
	cls := u("CloudMountProtocol")
	if !protoReg {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(protoProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		protoReg = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("添加 SMB / S3 / 官方授权配置"), wsOverlapped, 0x80000000, 0x80000000, g.px(690), g.px(455), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	protoWin = w
	g.win = w
	g.label("服务协议", 20, 15, 140, 26)
	protoKind = g.control("COMBOBOX", "", 0x3|wsTabstop, 165, 12, 475, 130, 830)
	combo(protoKind, []string{"SMB 局域网共享", "S3 兼容对象存储"}, "SMB 局域网共享")
	g.label("配置名称", 20, 60, 140, 26)
	protoName = g.control("EDIT", "SMB", wsBorder|wsTabstop|0x80, 165, 57, 475, 32, 831)
	g.label("服务地址", 20, 104, 140, 26)
	protoEndpoint = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 165, 101, 475, 32, 832)
	g.label("用户 / Access Key", 20, 148, 145, 28)
	protoUser = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 165, 145, 475, 32, 833)
	g.label("密码 / Secret Key", 20, 192, 145, 28)
	protoSecret = g.control("EDIT", "", wsBorder|wsTabstop|0x80|0x20, 165, 189, 475, 32, 834)
	g.label("S3 区域", 20, 236, 145, 28)
	protoRegion = g.control("EDIT", "us-east-1", wsBorder|wsTabstop|0x80, 165, 233, 475, 32, 835)
	protoInfo = g.label("", 20, 278, 625, 63)
	g.control("BUTTON", "保存配置", wsTabstop, 20, 348, 160, 38, 836)
	g.control("BUTTON", "其他 / 官方 OAuth", wsTabstop, 190, 348, 245, 38, 837)
	g.control("BUTTON", "取消", wsTabstop, 455, 348, 180, 38, 838)
	g.win = parent
	protoUpdate()
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func protoUpdate() {
	s3 := send(protoKind, cbGetSel, 0, 0) == 1
	if s3 {
		set(protoInfo, "S3：HTTPS 官方服务端点，不含桶路径。填写已授权密钥；默认 path-style。凭据由 rclone 保存在本机，勿共享配置文件。")
		pEnable.Call(protoRegion, 1)
		set(protoName, "S3")
	} else {
		set(protoInfo, "SMB：填写服务器主机名或 IPv4，端口 445。请只连接授权的局域网共享，保存后浏览选择共享目录。")
		pEnable.Call(protoRegion, 0)
		set(protoName, "SMB")
	}
	set(protoEndpoint, "")
	set(protoUser, "")
	set(protoSecret, "")
}
func protoClose() {
	set(protoSecret, "")
	pEnable.Call(app.win, 1)
	pDestroy.Call(protoWin)
	protoWin = 0
}
func protoProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		protoClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 830:
			if (w>>16)&0xffff == 1 {
				protoUpdate()
			}
			return 0
		case 838:
			protoClose()
			return 0
		case 837:
			protoClose()
			app.configure()
			return 0
		case 836:
			k := "smb"
			if send(protoKind, cbGetSel, 0, 0) == 1 {
				k = "s3"
			}
			s := StorageConfig{Kind: k, Name: textOf(protoName), Endpoint: textOf(protoEndpoint), User: textOf(protoUser), Secret: textOf(protoSecret), Region: textOf(protoRegion)}
			if _, e := storageParameters(s); e != nil {
				say(h, Product, e.Error(), 0x30)
				return 0
			}
			if say(h, "确认保存账号配置", "配置将仅保存到本机 rclone 文件，密码可能为混淆或未加密。尚未确认连接成功。继续？", 0x34) != 6 {
				return 0
			}
			protoClose()
			app.task("正在保存已授权账号配置…", func() func() {
				ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
				defer c()
				err := app.engine.ConfigureStorage(ctx, s)
				return func() {
					if err != nil {
						app.fail(err)
						return
					}
					app.refreshSelect(s.Name)
				}
			})
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
