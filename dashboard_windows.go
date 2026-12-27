//go:build windows

package main

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	idNavHome     = 700
	idNavMount    = 701
	idNavFiles    = 702
	idNavTasks    = 703
	idNavSettings = 704
	idAccount     = 705
	idAccountTest = 706
	idReadFiles   = 707
	idFileList    = 708
	idFileUp      = 709
	idFileMount   = 710
	idStats       = 711
	idTheme       = 712
	idFileOpen    = 713
)

func (g *gui) dashboard() {
	headline := g.label("CloudMount", 24, 20, 150, 38)
	send(headline, wmFont, g.titlefont, 1)
	g.label("云盘工作台 · v"+Version, 24, 60, 168, 25)
	for i, t := range []string{"概览 / 云盘", "盘符挂载", "文件浏览", "传输与缓存", "设置与帮助"} {
		g.button(t, 22, 112+i*62, 158, 46, idNavHome+i)
	}
	g.issueGlobal = g.label("", 24, 420, 158, 46)
	g.label("个人非商业用途\n授权服务 · 本机运行", 24, 470, 158, 70)
	g.dep = g.label("组件：正在检查…", 210, 18, 750, 27)
	g.status = g.label("状态：就绪", 210, 625, 750, 42)
	g.page = 0
	g.pageBuilding = true
	g.heading("云盘概览", "首次使用：点「新增云账户」→选择网盘→官方授权→选择盘符挂载。")
	g.summary = g.label("0 个云盘 · 0 个挂载盘符", 210, 122, 720, 36)
	send(g.summary, wmFont, g.titlefont, 1)
	g.accountList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 210, 170, 740, 300, idAccount)
	g.button("新增云账户", 210, 490, 165, 42, idDAV)
	g.button("管理配置", 385, 490, 165, 42, idConfigure)
	g.button("测试所选连接", 560, 490, 180, 42, idAccountTest)
	g.button("刷新云盘", 750, 490, 200, 42, idRefresh)
	g.button("浏览所选云盘", 210, 546, 240, 43, idNavFiles)
	g.button("配置盘符挂载", 466, 546, 240, 43, idNavMount)
	g.button("SMB / S3 / 其他", 720, 546, 230, 43, idProtocol)
	g.page = 1
	g.heading("盘符挂载", "固定盘与网络盘 · 只读默认 · 安全卸载保护")
	g.label("云盘", 210, 126, 145, 26)
	g.remote = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 350, 122, 600, 200, 201)
	g.label("相对目录", 210, 170, 145, 26)
	g.path = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 350, 166, 445, 32, 202)
	g.button("选择目录", 810, 166, 140, 32, idBrowse)
	g.label("盘符 / 类型", 210, 214, 145, 26)
	g.drive = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 350, 210, 100, 170, 203)
	g.mode = g.control("COMBOBOX", "", 0x3|wsTabstop, 462, 210, 488, 140, 204)
	combo(g.mode, []string{"本地磁盘（固定驱动器）", "本地网络磁盘（网络驱动器）"}, "本地磁盘（固定驱动器）")
	g.readonly = g.control("BUTTON", "只读挂载（推荐）", 0x3|wsTabstop, 350, 258, 220, 32, 205)
	send(g.readonly, bmSetCheck, 1, 0)
	g.label("可写缓存上限 GiB", 580, 262, 180, 28)
	g.cacheChoice = g.control("COMBOBOX", "", 0x3|wsTabstop, 770, 258, 180, 140, 207)
	combo(g.cacheChoice, []string{"1", "5", "10", "20", "50", "100"}, "5")
	g.button("挂载所选云盘", 350, 302, 230, 43, idMount)
	g.label("当前挂载 · 选择一个盘符进行操作", 210, 368, 740, 30)
	g.list = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x100, 210, 402, 740, 150, 206)
	g.button("打开资源管理器", 210, 564, 220, 43, idOpen)
	g.button("安全卸载", 440, 564, 200, 43, idUnmount)
	g.issueButton = g.button("挂载异常 / 核对", 650, 564, 300, 43, idMountIssues)
	g.page = 2
	g.heading("文件浏览", "文件浏览与传输 · 云端写操作必须单独确认。")
	g.fileRemote = g.label("未选云盘", 210, 124, 740, 26)
	g.filePath = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 210, 160, 590, 33, 714)
	g.button("读取目录", 810, 160, 140, 33, idReadFiles)
	g.fileList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 210, 211, 740, 250, idFileList)
	g.button("上传文件", 210, 476, 130, 36, idUpload)
	g.button("上传目录", 350, 476, 135, 36, idUploadFolder)
	g.button("下载所选", 495, 476, 145, 36, idDownload)
	g.button("新建目录", 650, 476, 130, 36, idNewFolder)
	g.button("删除文件", 790, 476, 160, 36, idDeleteFile)
	g.button("上一级", 210, 546, 100, 43, idFileUp)
	g.button("进入目录", 320, 546, 125, 43, idFileOpen)
	g.button("挂载目录", 455, 546, 140, 43, idFileMount)
	g.button("跨云复制", 605, 546, 150, 43, idCrossCopy)
	g.button("移动 / 改名", 765, 546, 185, 43, idMoveFile)
	g.page = 3
	g.heading("传输与缓存", "顺序任务队列 · 增量备份 · 失败可重试/取消 · 缓存独立查看。")
	g.statsSummary = g.label("尚未获取统计。", 210, 122, 740, 68)
	g.statsList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x100, 210, 200, 740, 112, 715)
	g.transferList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 210, 328, 740, 170, 727)
	g.button("刷新引擎状态", 210, 510, 180, 38, idStats)
	g.button("刷新任务", 400, 510, 145, 38, idTransferRefresh)
	g.button("重试失败", 555, 510, 155, 38, idRetry)
	g.button("清理已完成", 720, 510, 230, 38, idClearTasks)
	g.button("自动备份计划", 210, 560, 230, 38, idBackup)
	g.button("取消所选任务", 450, 560, 220, 38, idCancelTransfer)
	g.button("最近操作记录", 720, 560, 230, 38, idLog)
	g.page = 4
	g.heading("设置与帮助", "本机配置 · 当前版本 v"+Version+" · 更新来源由你确认")
	g.startup = g.control("BUTTON", "Windows 登录时启动本工具", 0x3|wsTabstop, 210, 132, 400, 34, idStartup)
	if startupEnabled(g.exe) {
		send(g.startup, bmSetCheck, 1, 0)
	}
	g.restoreButton = g.button("登录恢复", 210, 185, 740, 44, idRestore)
	g.showRestore()
	g.label("先成功挂载并在盘符页选择只读盘，才可启用恢复。", 210, 240, 740, 34)
	g.button("检查更新 / 更新源", 210, 300, 235, 44, idUpdate)
	g.button("使用手册 / 版本历史", 456, 300, 265, 44, idHelp)
	g.button("组件安装指引", 730, 300, 220, 44, idDriver)
	g.label("主题：", 210, 365, 130, 30)
	g.themeChoice = g.control("COMBOBOX", "", 0x3|wsTabstop, 350, 361, 240, 150, idTheme)
	combo(g.themeChoice, []string{"跟随系统", "浅色", "深色"}, themeLabel(g.settings.Theme))
	g.button("传输限流设置", 600, 360, 350, 40, idLimits)
	g.label("独立组件：OpenList "+OpenListVersion+"（AGPL-3.0） · rclone 1.76.1。高级配置在云盘概览；请勿共享本机凭据配置。", 210, 420, 740, 60)
	g.pageBuilding = false
	g.showPage(0)
	g.applyTheme()
	g.refreshDrives()
	if g.engine.Binary == "" {
		set(g.dep, "组件：缺少已验 SHA-256 的 rclone · 见设置与帮助")
	} else if driverPresent() {
		set(g.dep, "组件：已检测 WinFsp · 官方 rclone 已校验")
	} else {
		set(g.dep, "组件：未检测到 WinFsp · 先安装官方驱动")
	}
}
func (g *gui) heading(title, sub string) {
	h := g.label(title, 210, 47, 740, 39)
	send(h, wmFont, g.titlefont, 1)
	g.label(sub, 210, 86, 740, 35)
}
func (g *gui) showPage(i int) {
	if i < 0 || i >= len(g.pages) {
		return
	}
	for j, controls := range g.pages {
		for _, h := range controls {
			v := uintptr(0)
			if j == i {
				v = 5
			}
			pShow.Call(h, v)
		}
	}
	g.page = i
	if i == 3 && g.transferQueue != nil {
		g.refreshTransfers()
	}
	if i == 2 {
		r := comboText(g.remote)
		if r != g.browseRemote {
			g.browseRemote = r
			g.browsePath = ""
			g.entries = nil
			g.browseLoaded = false
			set(g.filePath, "")
			send(g.fileList, lbReset, 0, 0)
		}
		set(g.fileRemote, "云盘："+r+" · 请选择「读取目录」")
	}
}
func (g *gui) syncAccounts(rem []string, prev string) {
	g.remoteNames = append([]string(nil), rem...)
	send(g.accountList, lbReset, 0, 0)
	for _, name := range rem {
		typ := "官方 rclone 配置"
		if m, ok := g.settings.DAV[name]; ok {
			switch m.Preset {
			case DAVOpenList:
				typ = "OpenList"
			case DAVNutstore:
				typ = "坚果云"
			default:
				typ = "WebDAV"
			}
		}
		n := 0
		for _, p := range g.selected {
			if p.Remote == name && occupied(p.Drive) {
				n++
			}
		}
		state := g.accountStates[name]
		if state == "" {
			state = "未检测"
		}
		send(g.accountList, lbAdd, 0, ptr(fmt.Sprintf("%s  |  %s  |  %d 个挂载  |  %s", name, typ, n, state)))
	}
	for i, n := range rem {
		if n == prev || prev == "" && i == 0 {
			send(g.accountList, lbSetSel, uintptr(i), 0)
			break
		}
	}
	set(g.summary, fmt.Sprintf("%d 个云盘 · %d 个管理中的挂载盘符", len(rem), len(g.selected)))
}
func (g *gui) accountSelected() {
	i := int32(send(g.accountList, lbGetSel, 0, 0))
	if i >= 0 && int(i) < len(g.remoteNames) {
		send(g.remote, cbSetSel, uintptr(i), 0)
		set(g.path, "")
		send(g.readonly, bmSetCheck, 1, 0)
	}
}
func (g *gui) accountTest() {
	g.accountSelected()
	name := comboText(g.remote)
	if name == "" {
		g.fail(fmt.Errorf("请选择云盘。"))
		return
	}
	g.task("正在检查所选云盘根目录…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 25*time.Second)
		defer c()
		e := g.engine.TestSavedRemote(ctx, name)
		return func() {
			if e != nil {
				g.accountStates[name] = "连接未确认"
				g.syncAccounts(g.remoteNames, name)
				g.fail(e)
			} else {
				g.accountStates[name] = "根目录可读"
				g.syncAccounts(g.remoteNames, name)
				set(g.status, "根目录可读；未验证写权限。")
			}
		}
	})
}
func (g *gui) readFiles(raw string) {
	name := g.browseRemote
	if name == "" {
		g.fail(fmt.Errorf("先在概览选择云盘。"))
		return
	}
	path, e := normalizeRemotePath(raw)
	if e != nil {
		g.fail(e)
		return
	}
	g.task("只读查询当前目录…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		entries, e := g.engine.ListEntries(ctx, name, path)
		return func() {
			if e != nil {
				g.fail(e)
				return
			}
			g.browsePath = path
			g.browseLoaded = true
			g.entries = entries
			set(g.filePath, path)
			send(g.fileList, lbReset, 0, 0)
			for _, x := range entries {
				typ := "文件   "
				size := sizeText(x.Size)
				if x.IsDir {
					typ = "目录   "
					size = "—"
				}
				send(g.fileList, lbAdd, 0, ptr(typ+x.Name+"    ·    "+size))
			}
			set(g.status, fmt.Sprintf("已读取 %d 个条目；未下载文件。", len(entries)))
		}
	})
}
func (g *gui) fileOpen() {
	i := int32(send(g.fileList, lbGetSel, 0, 0))
	if i < 0 || int(i) >= len(g.entries) {
		return
	}
	x := g.entries[i]
	if !x.IsDir {
		say(g.win, Product, "尚未下载此文件。请挂载该目录后用资源管理器访问。", 0x40)
		return
	}
	p := x.Name
	if g.browsePath != "" {
		p = g.browsePath + "/" + p
	}
	g.readFiles(p)
}
func (g *gui) fileUp() {
	p := g.browsePath
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[:i]
	} else {
		p = ""
	}
	g.readFiles(p)
}
func (g *gui) statsRefresh() {
	g.task("读取官方引擎传输与缓存状态…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 12*time.Second)
		defer c()
		s, e := g.engine.StatusSnapshot(ctx)
		return func() {
			send(g.statsList, lbReset, 0, 0)
			if e != nil {
				set(g.statsSummary, e.Error())
				set(g.status, "未获取统计。")
				return
			}
			set(g.statsSummary, fmt.Sprintf("累计传输 %s · 平均速度 %s/s\n已完成文件 %d · 累计错误 %d", sizeText(s.Bytes), sizeText(int64(s.Speed)), s.Transfers, s.Errors))
			for _, q := range s.Mounts {
				line := q.Drive + "  只读 · 无写缓存"
				if !q.ReadOnly {
					if !q.Known {
						line = q.Drive + "  写缓存状态未知"
					} else {
						line = fmt.Sprintf("%s  待传 %d · 上传中 %d · 错误 %d · 缓存 %s", q.Drive, q.Pending, q.Uploading, q.Errors, sizeText(q.BytesUsed))
						if q.OutOfSpace {
							line += " · 缓存空间不足"
						}
						if q.MetadataUnsafe {
							line += " · 有未同步或未知缓存（不可卸载）"
						}
					}
				}
				send(g.statsList, lbAdd, 0, ptr(line))
			}
			set(g.status, "已刷新本地引擎快照。")
		}
	})
}

// This opt-in test creates the native application window hidden, checks all
// navigation groups and theme switches without starting the remote engine.
func (g *gui) verifyDashboard() int {
	getStyle := u32.NewProc("GetWindowLongPtrW")
	for i := 0; i < len(g.pages); i++ {
		g.showPage(i)
		for j, hs := range g.pages {
			if len(hs) == 0 {
				return 11
			}
			for _, h := range hs {
				if h == 0 {
					return 12
				}
				style, _, _ := getStyle.Call(h, uintptr(^uint32(15)))
				visible := style&wsVisible != 0
				if visible != (j == i) {
					return 13
				}
			}
		}
	}
	for _, theme := range []string{"light", "dark", ""} {
		g.settings.Theme = theme
		g.applyTheme()
		if g.themeBrush == 0 || g.themeControlBrush == 0 {
			return 14
		}
	}
	if len(g.engine.Profiles()) != 0 {
		return 15
	}
	return 0
}
