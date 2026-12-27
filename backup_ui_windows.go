//go:build windows

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	idBackup         = 740
	idLimits         = 741
	idCancelTransfer = 742
)

var backupWin, backupList, backupSource, backupSourcePath, backupTarget, backupTargetPath, backupInterval, backupEnabled, backupStatus uintptr
var backupRegistered bool
var backupEditID string

func (g *gui) scheduleBackup() {
	if g.settingsError != "" || g.testMode || g.busy || g.transferQueue == nil || g.transferQueue.Busy() || backupWin != 0 || limitsWin != 0 {
		return
	}
	if enabled, _, _ := u32.NewProc("IsWindowEnabled").Call(g.win); enabled == 0 {
		return
	}
	now := time.Now()
	for i, p := range g.settings.BackupPlans {
		if !dueBackup(p, now, g.transferQueue.Snapshot()) {
			continue
		}
		// Persist the next due time before any scheduled side effect.
		// If settings or queue persistence fails, do not launch a duplicate.
		g.settings.BackupPlans[i].Next = now.Add(time.Duration(p.IntervalHours) * time.Hour)
		if e := saveSettings(g.settingsPath, g.settings); e != nil {
			g.settings.BackupPlans[i].Next = p.Next
			g.settingsError = "定时备份已暂停：计划保存失败，未排队。请检查权限/文件占用并重启。"
			set(g.status, g.settingsError)
			return
		}
		id, e := g.transferQueue.Enqueue(TransferRequest{Backup: &p})
		if e != nil {
			set(g.status, "定时备份未排队，需检查任务历史并手动运行")
			return
		}
		set(g.status, fmt.Sprintf("已授权定时备份任务 #%d 排队", id))
		return
	}
}
func (g *gui) cancelTransfer() {
	i := int32(send(g.transferList, lbGetSel, 0, 0))
	if i < 0 || int(i) >= len(g.transferJobs) {
		return
	}
	if say(g.win, "取消任务", "停止所选任务；已经写入的部分文件不会自动删除，之后可以手工核对重试。继续？", 0x34) != 6 {
		return
	}
	if e := g.transferQueue.Cancel(g.transferJobs[i].ID); e != nil {
		g.fail(e)
	} else {
		g.refreshTransfers()
	}
}
func (g *gui) backupDialog() {
	if len(g.remoteNames) == 0 && !g.testMode {
		g.fail(fmt.Errorf("请先添加并验证至少一个目标云盘账户。"))
		return
	}
	cls := u("CloudMountBackupPlans")
	if !backupRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(backupProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		backupRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("自动备份 · 计划与增量"), wsOverlapped, 0x80000000, 0x80000000, g.px(820), g.px(650), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	backupWin = w
	backupEditID = ""
	g.win = w
	g.label("选择本地/云端源和云盘目标；相同内容跳过，变化保留新版本，不删除目标。", 20, 18, 770, 45)
	backupList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 20, 66, 770, 105, 890)
	g.control("BUTTON", "新建", wsTabstop, 20, 178, 105, 35, 891)
	g.control("BUTTON", "删除计划（不删文件）", wsTabstop, 135, 178, 220, 35, 892)
	g.label("源类型 / 云盘", 20, 228, 150, 33)
	backupSource = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 180, 226, 610, 145, 893)
	g.label("源目录", 20, 268, 150, 33)
	backupSourcePath = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 180, 266, 480, 31, 894)
	g.control("BUTTON", "选择本地目录", wsTabstop, 670, 266, 120, 31, 895)
	g.label("目标云盘", 20, 308, 150, 33)
	backupTarget = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 180, 306, 610, 145, 896)
	g.label("目标相对目录", 20, 348, 150, 33)
	backupTargetPath = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 180, 346, 610, 31, 897)
	g.label("时间间隔（小时）", 20, 388, 150, 33)
	backupInterval = g.control("COMBOBOX", "", 0x3|wsTabstop, 180, 386, 180, 145, 898)
	backupEnabled = g.control("BUTTON", "启用定时备份（软件运行时）", 0x3|wsTabstop, 380, 384, 410, 36, 899)
	backupStatus = g.label("未授权定时备份。首次保存需要明确确认。", 20, 434, 770, 48)
	g.control("BUTTON", "保存计划", wsTabstop, 20, 495, 180, 42, 900)
	g.control("BUTTON", "立即运行", wsTabstop, 215, 495, 180, 42, 901)
	g.control("BUTTON", "关闭", wsTabstop, 410, 495, 180, 42, 902)
	g.win = parent
	pEnable.Call(parent, 0)
	backupRefreshList()
	backupFill(BackupPlan{IntervalHours: 24})
	if !g.testMode {
		pShow.Call(w, 1)
		pUpdate.Call(w)
	}
}
func backupRefreshList() {
	send(backupList, lbReset, 0, 0)
	for _, p := range app.settings.BackupPlans {
		src := p.SourceLocal
		if src == "" {
			src = p.SourceRemote + ":" + p.SourcePath
		}
		status := "暂停"
		if p.Enabled {
			status = "已启用"
		}
		send(backupList, lbAdd, 0, ptr(status+" · "+src+" → "+p.TargetRemote+":"+p.TargetPath))
	}
}
func backupFill(p BackupPlan) {
	backupEditID = p.ID
	names := append([]string{"本地目录"}, app.remoteNames...)
	source := p.SourceRemote
	if source == "" {
		source = "本地目录"
	}
	combo(backupSource, names, source)
	s := p.SourcePath
	if p.SourceLocal != "" {
		s = p.SourceLocal
	}
	set(backupSourcePath, s)
	combo(backupTarget, app.remoteNames, p.TargetRemote)
	set(backupTargetPath, p.TargetPath)
	combo(backupInterval, []string{"1", "6", "24", "168"}, strconv.Itoa(p.IntervalHours))
	if p.Enabled {
		send(backupEnabled, bmSetCheck, 1, 0)
	} else {
		send(backupEnabled, bmSetCheck, 0, 0)
	}
	set(backupStatus, "默认不删除目标；冲突保存到 .cloudmount-versions。软件关闭时不运行。")
}
func backupForm() (BackupPlan, error) {
	p := BackupPlan{ID: backupEditID, TargetRemote: comboText(backupTarget), TargetPath: strings.TrimSpace(textOf(backupTargetPath)), Enabled: send(backupEnabled, bmCheck, 0, 0) == 1}
	p.IntervalHours, _ = strconv.Atoi(comboText(backupInterval))
	src := comboText(backupSource)
	if src == "本地目录" {
		p.SourceLocal = textOf(backupSourcePath)
	} else {
		p.SourceRemote = src
		p.SourcePath = strings.TrimSpace(textOf(backupSourcePath))
	}
	if p.ID == "" {
		x, e := randomSecret()
		if e != nil || len(x) < 12 {
			return p, fmt.Errorf("无法生成计划编号")
		}
		p.ID = "Backup-" + x[:12]
	}
	p.Next = time.Now().Add(time.Duration(p.IntervalHours) * time.Hour)
	return p, validateBackup(p)
}
func backupClose() { pEnable.Call(app.win, 1); pDestroy.Call(backupWin); backupWin = 0 }
func backupProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		backupClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 890:
			if (w>>16)&0xffff == 1 {
				i := int32(send(backupList, lbGetSel, 0, 0))
				if i >= 0 && int(i) < len(app.settings.BackupPlans) {
					backupFill(app.settings.BackupPlans[i])
				}
			}
			return 0
		case 891:
			backupFill(BackupPlan{IntervalHours: 24})
			return 0
		case 895:
			if comboText(backupSource) != "本地目录" {
				say(h, Product, "请选择本地目录作为源。", 0x30)
				return 0
			}
			parent := app.win
			app.win = h
			dir := app.chooseFolder("选择要备份的本地源目录")
			app.win = parent
			if dir != "" {
				set(backupSourcePath, dir)
			}
			return 0
		case 892:
			if backupEditID == "" {
				return 0
			}
			if say(h, "删除计划", "仅删除定时计划，不取消已排队任务、不删除任何源或目标文件。继续？", 0x34) != 6 {
				return 0
			}
			old := app.settings.BackupPlans
			next := []BackupPlan{}
			for _, p := range old {
				if p.ID != backupEditID {
					next = append(next, p)
				}
			}
			app.settings.BackupPlans = next
			if e := saveSettings(app.settingsPath, app.settings); e != nil {
				app.settings.BackupPlans = old
				app.fail(e)
				return 0
			}
			backupRefreshList()
			backupFill(BackupPlan{IntervalHours: 24})
			return 0
		case 900, 901:
			p, e := backupForm()
			if e != nil {
				set(backupStatus, e.Error())
				return 0
			}
			if say(h, "确认备份授权", "源： "+p.SourceLocal+p.SourceRemote+":"+p.SourcePath+"\n目标："+p.TargetRemote+":"+p.TargetPath+"\n仅新增、相同内容跳过、变化保存独立版本，不删除。定时启用后在软件运行时按间隔执行。别选择映射到同一物理云根的重复别名。继续？", 0x34) != 6 {
				return 0
			}
			old := append([]BackupPlan(nil), app.settings.BackupPlans...)
			found := false
			for i, v := range app.settings.BackupPlans {
				if v.ID == p.ID {
					app.settings.BackupPlans[i] = p
					found = true
					break
				}
			}
			if !found {
				app.settings.BackupPlans = append(app.settings.BackupPlans, p)
			}
			if e = saveSettings(app.settingsPath, app.settings); e != nil {
				app.settings.BackupPlans = old
				set(backupStatus, "保存失败")
				return 0
			}
			backupEditID = p.ID
			backupRefreshList()
			set(backupStatus, "计划已保存；下次："+p.Next.Local().Format("2006-01-02 15:04"))
			if w&0xffff == 901 {
				id, e := app.transferQueue.Enqueue(TransferRequest{Backup: &p})
				if e != nil {
					set(backupStatus, e.Error())
					return 0
				}
				backupClose()
				app.showPage(3)
				app.refreshTransfers()
				set(app.status, fmt.Sprintf("备份任务 #%d 已排队", id))
			}
			return 0
		case 902:
			backupClose()
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}

var limitsWin, limFiles, limUp, limDown, limAPI uintptr
var limitsRegistered bool

func (g *gui) limitsDialog() {
	if g.transferQueue.Busy() || len(g.engine.Profiles()) > 0 {
		g.fail(fmt.Errorf("请先等待任务结束并卸载盘符，再修改引擎限流。"))
		return
	}
	cls := u("CloudMountTransferLimits")
	if !limitsRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(limitsProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		limitsRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("传输限流 · 保守保护"), wsOverlapped, 0x80000000, 0x80000000, g.px(640), g.px(425), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	limitsWin = w
	g.win = w
	l := g.settings.Limits.effective()
	g.label("单队列一次执行一个任务；普通目录并发文件可调；增量备份逐文件校验。", 20, 18, 585, 50)
	g.label("并发文件（1–4）", 20, 79, 300, 32)
	limFiles = g.control("EDIT", strconv.Itoa(l.Parallel), wsBorder|wsTabstop|0x80, 340, 75, 245, 32, 910)
	g.label("上传 KiB/s", 20, 122, 300, 32)
	limUp = g.control("EDIT", strconv.Itoa(l.UploadKiB), wsBorder|wsTabstop|0x80, 340, 118, 245, 32, 911)
	g.label("下载 KiB/s", 20, 165, 300, 32)
	limDown = g.control("EDIT", strconv.Itoa(l.DownloadKiB), wsBorder|wsTabstop|0x80, 340, 161, 245, 32, 912)
	g.label("API 请求/秒（1–5）", 20, 208, 300, 32)
	limAPI = g.control("EDIT", strconv.Itoa(l.APIRequests), wsBorder|wsTabstop|0x80, 340, 204, 245, 32, 913)
	g.label("挂载引擎与任务进程各分配一半总限额；OpenList 等第三方后台不受该限额控制，不承诺绝不封号。", 20, 251, 585, 60)
	g.control("BUTTON", "保存", wsTabstop, 20, 314, 265, 40, 914)
	g.control("BUTTON", "取消", wsTabstop, 320, 314, 265, 40, 915)
	g.win = parent
	pEnable.Call(parent, 0)
	if !g.testMode {
		pShow.Call(w, 1)
		pUpdate.Call(w)
	}
}
func limitsClose() { pEnable.Call(app.win, 1); pDestroy.Call(limitsWin); limitsWin = 0 }
func limitsProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		limitsClose()
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 915:
			limitsClose()
			return 0
		case 914:
			a, _ := strconv.Atoi(textOf(limFiles))
			b, _ := strconv.Atoi(textOf(limUp))
			c, _ := strconv.Atoi(textOf(limDown))
			d, _ := strconv.Atoi(textOf(limAPI))
			limits := TransferLimits{a, b, c, d}
			if e := validateLimits(limits); e != nil {
				say(h, Product, e.Error(), 0x30)
				return 0
			}
			limitsClose()
			app.task("正在安全应用限流设置…", func() func() {
				ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
				defer c()
				e := app.engine.Close(ctx)
				return func() {
					if e != nil {
						app.fail(e)
						return
					}
					old := app.settings.Limits
					app.settings.Limits = limits
					if e := saveSettings(app.settingsPath, app.settings); e != nil {
						app.settings.Limits = old
						app.fail(e)
						return
					}
					app.engine.mu.Lock()
					app.engine.Limits = limits
					app.engine.mu.Unlock()
					say(app.win, Product, "限流已保存，之后新任务及引擎使用新设置。", 0x40)
				}
			})
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}

func (g *gui) verifyBackupUI() int {
	old := g.remoteNames
	g.remoteNames = []string{"fixture-cloud"}
	g.backupDialog()
	if backupWin == 0 || backupSource == 0 || backupTarget == 0 || backupEnabled == 0 {
		return 41
	}
	set(backupSourcePath, filepath.Join(os.TempDir(), "CloudMountSyntheticSource"))
	set(backupTargetPath, "backup")
	if p, e := backupForm(); e != nil || p.TargetRemote != "fixture-cloud" || p.Enabled {
		return 42
	}
	backupClose()
	g.remoteNames = old
	g.limitsDialog()
	if limitsWin == 0 || limFiles == 0 || limAPI == 0 {
		return 43
	}
	limitsClose()
	return 0
}
