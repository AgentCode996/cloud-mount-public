//go:build windows

package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	idUpload          = 720
	idDownload        = 721
	idNewFolder       = 722
	idDeleteFile      = 723
	idRetry           = 724
	idTransferRefresh = 725
	idProtocol        = 726
	idCrossCopy       = 728
	idMoveFile        = 729
)

type openFileName struct {
	Size                                     uint32
	Owner, Instance                          uintptr
	Filter, CustomFilter                     *uint16
	MaxCustomFilter, FilterIndex             uint32
	File                                     *uint16
	MaxFile                                  uint32
	FileTitle                                *uint16
	MaxFileTitle                             uint32
	InitialDir, Title                        *uint16
	Flags                                    uint32
	FileOffset, FileExtension                uint16
	DefExt                                   *uint16
	CustomData, Hook, TemplateName, Reserved uintptr
	ReservedWord, FlagsEx                    uint32
}

func (g *gui) chooseFile(save bool, suggested string) string {
	buf := make([]uint16, 32768)
	if suggested != "" {
		copy(buf, syscall.StringToUTF16(suggested))
	}
	of := openFileName{Size: uint32(unsafe.Sizeof(openFileName{})), Owner: g.win, File: &buf[0], MaxFile: uint32(len(buf)), Flags: 0x80000 | 0x8 | 0x800}
	method := "GetOpenFileNameW"
	if save {
		method = "GetSaveFileNameW"
		of.Title = u("选择下载保存路径（不得覆盖现有文件）")
	} else {
		of.Flags |= 0x1000
		of.Title = u("选择要上传的单个文件")
	}
	p := syscall.NewLazyDLL("comdlg32.dll").NewProc(method)
	r, _, _ := p.Call(uintptr(unsafe.Pointer(&of)))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
func (g *gui) selectedFile() (CloudEntry, string, bool) {
	i := int32(send(g.fileList, lbGetSel, 0, 0))
	if i < 0 || int(i) >= len(g.entries) || g.entries[i].IsDir {
		return CloudEntry{}, "", false
	}
	x := g.entries[i]
	p, e := safeChildPath(g.browsePath, x.Name)
	return x, p, e == nil
}
func (g *gui) uploadFile() {
	if g.browseRemote == "" || !g.browseLoaded {
		g.fail(fmt.Errorf("请先成功读取目标云盘目录。"))
		return
	}
	local := g.chooseFile(false, "")
	if local == "" {
		return
	}
	p, e := safeChildPath(g.browsePath, filepath.Base(local))
	if e != nil {
		g.fail(e)
		return
	}
	if say(g.win, "确认上传文件", "将把所选本地文件上传到：\n"+g.browseRemote+":"+p+"\n只允许新文件，不覆盖已存在文件。确认授权写入？", 0x34) != 6 {
		return
	}
	id, e := g.transferQueue.Enqueue(TransferRequest{Remote: g.browseRemote, Path: p, Local: local, Upload: true})
	if e != nil {
		g.fail(e)
		return
	}
	set(g.status, fmt.Sprintf("上传任务 #%d 已排队。可在传输页查看。", id))
	g.showPage(3)
	g.refreshTransfers()
}
func (g *gui) downloadFile() {
	x, p, ok := g.selectedEntry()
	if !ok {
		g.fail(fmt.Errorf("请选择一个文件或目录。"))
		return
	}
	local := ""
	if x.IsDir {
		parent := g.chooseFolder("选择下载目录的本地父目录（将创建新目录）")
		if parent != "" {
			local = filepath.Join(parent, x.Name)
		}
	} else {
		local = g.chooseFile(true, x.Name)
	}
	if local == "" {
		return
	}
	if say(g.win, "确认下载", "下载 "+g.browseRemote+":"+p+" 到你选定的本地路径，不覆盖现有内容。继续？", 0x34) != 6 {
		return
	}
	id, e := g.transferQueue.Enqueue(TransferRequest{Remote: g.browseRemote, Path: p, Local: local, Directory: x.IsDir})
	if e != nil {
		g.fail(e)
		return
	}
	set(g.status, fmt.Sprintf("下载任务 #%d 已排队。", id))
	g.showPage(3)
	g.refreshTransfers()
}

func (g *gui) deleteFile() {
	x, p, ok := g.selectedFile()
	if !ok {
		g.fail(fmt.Errorf("请选择一个普通文件。目录不会递归删除。"))
		return
	}
	if g.transferQueue.Busy() {
		g.fail(fmt.Errorf("请等待当前传输任务结束。"))
		return
	}
	remote, base := g.browseRemote, g.browsePath
	if say(g.win, "删除云端文件（不可保证恢复）", "将删除：\n"+remote+":"+p+"\n大小："+sizeText(x.Size)+"\n这会删除云端原文件，可能无法恢复。确定删除？", 0x34) != 6 {
		return
	}
	g.task("正在核实并删除单个文件…", func() func() {
		ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		e := g.engine.DeleteFile(ctx, remote, p, x.Size)
		return func() {
			if e != nil {
				g.fail(e)
				return
			}
			g.readFiles(base)
		}
	})
}

var promptWindow, promptEdit uintptr
var promptCallback func(string)
var promptReg bool

func (g *gui) folderPrompt() {
	if g.browseRemote == "" || !g.browseLoaded || g.transferQueue.Busy() {
		g.fail(fmt.Errorf("先读取目录，并等待传输完成。"))
		return
	}
	remote, base := g.browseRemote, g.browsePath
	g.textPrompt("新建云端文件夹", "输入单个新目录名称：", func(name string) {
		if _, err := safeChildPath(base, name); err != nil {
			g.fail(err)
			return
		}
		if say(g.win, "确认创建目录", "将在 "+remote+":"+base+" 中创建 "+name+"，不覆盖现有内容。继续？", 0x34) != 6 {
			return
		}
		g.task("正在创建目录…", func() func() {
			ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
			defer c()
			e := g.engine.CreateFolder(ctx, remote, base, name)
			return func() {
				if e != nil {
					g.fail(e)
					return
				}
				g.readFiles(base)
			}
		})
	})
}
func (g *gui) textPrompt(title, label string, callback func(string)) {
	cls := u("CloudMountTextPrompt")
	if !promptReg {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(promptProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		promptReg = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr(title), wsOverlapped, 0x80000000, 0x80000000, g.px(520), g.px(210), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	promptWindow = w
	promptCallback = callback
	g.win = w
	g.label(label, 20, 20, 460, 30)
	promptEdit = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 20, 55, 460, 35, 801)
	g.control("BUTTON", "确定", wsTabstop, 240, 108, 115, 38, 802)
	g.control("BUTTON", "取消", wsTabstop, 365, 108, 115, 38, 803)
	g.win = parent
	pEnable.Call(parent, 0)
	pShow.Call(w, 1)
	pUpdate.Call(w)
}
func promptProc(h, m, w, l uintptr) uintptr {
	if m == wmClose || m == wmCommand && (w&0xffff == 802 || w&0xffff == 803) {
		var s string
		fn := promptCallback
		if m == wmCommand && w&0xffff == 802 {
			s = textOf(promptEdit)
		} else {
			fn = nil
		}
		promptCallback = nil
		promptWindow = 0
		pEnable.Call(app.win, 1)
		pDestroy.Call(h)
		if fn != nil {
			fn(s)
		}
		return 0
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
func (g *gui) refreshTransfers() {
	if g.transferQueue == nil {
		return
	}
	old := int32(send(g.transferList, lbGetSel, 0, 0))
	selectedID := 0
	if old >= 0 && int(old) < len(g.transferJobs) {
		selectedID = g.transferJobs[old].ID
	}
	g.transferJobs = g.transferQueue.Snapshot()
	if e := g.transferQueue.HistoryError(); e != "" && textOf(g.status) != e {
		set(g.status, e)
	}
	send(g.transferList, lbReset, 0, 0)
	for i, j := range g.transferJobs {
		op := "下载"
		if j.Request.Upload {
			op = "上传"
		}
		if j.Request.TargetRemote != "" {
			op = "云端复制"
		}
		if j.Request.Move {
			op = "移动/改名"
		}
		if j.Request.Directory {
			op += "目录"
		}
		if j.Request.Backup != nil {
			op = "增量备份"
		}
		line := fmt.Sprintf("#%d %s · %s · %s · %s / %s · 尝试%d", j.ID, op, j.State, filepath.Base(j.Request.Path), sizeText(j.Bytes), sizeText(j.Total), j.Attempts)
		if j.Request.Backup != nil {
			line += " · " + j.Request.Backup.ID
		}
		if j.Summary != "" {
			line += " · " + j.Summary
		}
		if j.State == "执行中" {
			line += " · " + sizeText(int64(j.Speed)) + "/s"
		}
		if j.Error != "" {
			line += " · " + j.Error
		}
		send(g.transferList, lbAdd, 0, ptr(line))
		if j.ID == selectedID {
			send(g.transferList, lbSetSel, uintptr(i), 0)
		}
	}
}
func (g *gui) retryTransfer() {
	i := int32(send(g.transferList, lbGetSel, 0, 0))
	if i < 0 || int(i) >= len(g.transferJobs) {
		g.fail(fmt.Errorf("请先选择失败任务。"))
		return
	}
	j := g.transferJobs[i]
	if j.State != "失败" && j.State != "中断" {
		g.fail(fmt.Errorf("只能重试失败或中断任务。"))
		return
	}
	if say(g.win, "重试传输", "再次执行任务，目录任务可能继续之前部分复制，仍不覆盖不同内容、不删除源。先检查目标是否正确。继续？", 0x34) != 6 {
		return
	}
	if err := g.transferQueue.Retry(j.ID); err != nil {
		g.fail(err)
	}
	g.refreshTransfers()
}

func (g *gui) crossCopy() {
	x, source, ok := g.selectedEntry()
	if !ok {
		g.fail(fmt.Errorf("先选择一个文件或目录。"))
		return
	}
	remote := g.browseRemote
	g.textPrompt("跨云复制 / 同云复制", "格式：云盘配置名:目录/新文件名（不覆盖）", func(input string) {
		target, path, ok := strings.Cut(input, ":")
		if !ok {
			g.fail(fmt.Errorf("请填写目标云盘名:文件路径。"))
			return
		}
		req := TransferRequest{Remote: remote, Path: source, TargetRemote: target, TargetPath: path, Directory: x.IsDir}
		if err := validateTransfer(req); err != nil {
			g.fail(err)
			return
		}
		known := false
		for _, n := range g.remoteNames {
			if n == target {
				known = true
			}
		}
		if !known {
			g.fail(fmt.Errorf("目标云盘未配置。"))
			return
		}
		if say(g.win, "确认云端复制", "将复制：\n"+remote+":"+source+"\n到："+target+":"+path+"\n源文件保留；目标不覆盖。确认授权？", 0x34) != 6 {
			return
		}
		id, err := g.transferQueue.Enqueue(req)
		if err != nil {
			g.fail(err)
			return
		}
		set(g.status, fmt.Sprintf("云端复制任务 #%d 已排队。", id))
		g.showPage(3)
		g.refreshTransfers()
	})
}

func (g *gui) moveFile() {
	_, source, ok := g.selectedFile()
	if !ok {
		g.fail(fmt.Errorf("先选择一个普通文件。"))
		return
	}
	remote := g.browseRemote
	g.textPrompt("同云盘移动 / 重命名", "输入目标相对文件路径（包括新文件名）：", func(path string) {
		req := TransferRequest{Remote: remote, Path: source, TargetRemote: remote, TargetPath: path, Move: true}
		if err := validateTransfer(req); err != nil {
			g.fail(err)
			return
		}
		if say(g.win, "确认移动云端文件", "将移动：\n"+remote+":"+source+"\n到："+remote+":"+path+"\n原位置将删除；目标已有文件不会覆盖。继续？", 0x34) != 6 {
			return
		}
		id, err := g.transferQueue.Enqueue(req)
		if err != nil {
			g.fail(err)
			return
		}
		set(g.status, fmt.Sprintf("移动任务 #%d 已排队。", id))
		g.showPage(3)
		g.refreshTransfers()
	})
}

const idUploadFolder = 730

// Native folder picker; the user chooses an existing directory. Upload picks the source;
// download picks a parent and creates a new directory named for the selected source.
type browseInfo struct {
	Owner, Root        uintptr
	DisplayName, Title *uint16
	Flags              uint32
	Callback, Param    uintptr
	Image              int32
}

func (g *gui) chooseFolder(title string) string {
	var display [260]uint16
	b := browseInfo{Owner: g.win, DisplayName: &display[0], Title: u(title), Flags: 0x1 | 0x40}
	shell := syscall.NewLazyDLL("shell32.dll")
	pidl, _, _ := shell.NewProc("SHBrowseForFolderW").Call(uintptr(unsafe.Pointer(&b)))
	if pidl == 0 {
		return ""
	}
	defer syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree").Call(pidl)
	buf := make([]uint16, 32768)
	r, _, _ := shell.NewProc("SHGetPathFromIDListW").Call(pidl, uintptr(unsafe.Pointer(&buf[0])))
	if r == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf)
}
func (g *gui) selectedEntry() (CloudEntry, string, bool) {
	i := int32(send(g.fileList, lbGetSel, 0, 0))
	if i < 0 || int(i) >= len(g.entries) {
		return CloudEntry{}, "", false
	}
	x := g.entries[i]
	p, e := safeChildPath(g.browsePath, x.Name)
	return x, p, e == nil
}
func (g *gui) uploadFolder() {
	if g.browseRemote == "" || !g.browseLoaded {
		g.fail(fmt.Errorf("请先读取目标云盘目录。"))
		return
	}
	local := g.chooseFolder("选择需要上传的完整目录")
	if local == "" {
		return
	}
	p, e := safeChildPath(g.browsePath, filepath.Base(local))
	if e != nil {
		g.fail(e)
		return
	}
	if say(g.win, "确认上传目录", "将复制整个目录到 "+g.browseRemote+":"+p+"，不删除源、不覆盖已存在文件。继续？", 0x34) != 6 {
		return
	}
	id, e := g.transferQueue.Enqueue(TransferRequest{Remote: g.browseRemote, Path: p, Local: local, Upload: true, Directory: true})
	if e != nil {
		g.fail(e)
		return
	}
	set(g.status, fmt.Sprintf("目录上传任务 #%d 已排队。", id))
	g.showPage(3)
	g.refreshTransfers()
}

const idClearTasks = 731

func (g *gui) clearCompleted() {
	if say(g.win, "清理历史", "只删除本机已完成任务记录，不删除任何云端或本地文件。继续？", 0x34) != 6 {
		return
	}
	if e := g.transferQueue.ClearCompleted(); e != nil {
		g.fail(e)
		return
	}
	g.refreshTransfers()
}
