//go:build windows

package main

import (
	"context"
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

const idMountIssues = 743

var issueWin, issueList, issueState, issueCheck, issueReview uintptr
var issueRegistered, issueBusy bool
var issueRows []MountIssue
var issueResults chan string

func (g *gui) refreshMountIssueButton() {
	if g.engine == nil || g.engine.issues == nil || g.issueButton == 0 {
		return
	}
	rows, health := g.engine.issues.snapshot()
	pending := 0
	for _, r := range rows {
		if !r.Reviewed {
			pending++
		}
	}
	caption := "挂载异常 / 核对"
	banner := ""
	if pending > 0 {
		caption = fmt.Sprintf("挂载异常：%d 待核对", pending)
		banner = "检测到挂载删除未确认：点「挂载异常 / 核对」，不能以Windows显示为准。"
	}
	if health != "" {
		caption = "挂载异常：记录故障"
		banner = health
	}
	set(g.issueButton, caption)
	if g.issueGlobal != 0 {
		if banner != "" {
			set(g.issueGlobal, caption+"\n请到盘符挂载页")
		} else {
			set(g.issueGlobal, "")
		}
	}
	if banner != "" && banner != g.issueBanner {
		set(g.status, banner)
	}
	g.issueBanner = banner
}
func (g *gui) mountIssueDialog() {
	cls := u("CloudMountMountIssues")
	if !issueRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(issueProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		issueRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("挂载异常 · 远端结果核对"), wsOverlapped, 0x80000000, 0x80000000, g.px(820), g.px(450), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	issueWin = w
	issueBusy = false
	issueResults = make(chan string, 1)
	g.win = w
	g.label("Windows 删除显示成功不等于远端确认。这里只记录已观察到的异常；无异常记录不代表所有操作成功。", 20, 18, 770, 55)
	issueList = g.control("LISTBOX", "", wsBorder|wsTabstop|wsVScroll|0x101, 20, 79, 770, 180, 920)
	issueState = g.label("", 20, 270, 770, 58)
	issueCheck = g.control("BUTTON", "只读核对远端", wsTabstop, 20, 345, 225, 42, 921)
	issueReview = g.control("BUTTON", "标记已人工核对", wsTabstop, 260, 345, 250, 42, 922)
	g.control("BUTTON", "关闭", wsTabstop, 530, 345, 260, 42, 923)
	g.win = parent
	pEnable.Call(parent, 0)
	issueRefresh()
	if !g.testMode {
		pShow.Call(w, 1)
		pUpdate.Call(w)
	}
}
func issueRefresh() {
	issueRows, health := app.engine.issues.snapshot()
	send(issueList, lbReset, 0, 0)
	for i := len(issueRows) - 1; i >= 0; i-- {
		send(issueList, lbAdd, 0, ptr(issueRows[i].label()))
	}
	if len(issueRows) > 0 {
		send(issueList, lbSetSel, 0, 0)
	}
	text := "选中记录后只读核对；已核对不是删除成功。确认后可安全卸载，再用文件浏览执行单独确认的、可验证删除。"
	if len(issueRows) == 0 {
		text = "目前没有已观察到的异常。重要删除仍请用程序内确认并核对远端。"
	}
	if health != "" {
		text = health
	}
	set(issueState, text)
	pEnable.Call(issueCheck, 0)
	pEnable.Call(issueReview, 0)
	if len(issueRows) > 0 && health == "" {
		r := issueRows[len(issueRows)-1]
		if r.Remote != "" && r.Path != "" {
			pEnable.Call(issueCheck, 1)
		}
		if !r.Reviewed {
			pEnable.Call(issueReview, 1)
		}
	}
}
func issueSelection() (MountIssue, bool) {
	idx := int32(send(issueList, lbGetSel, 0, 0))
	if idx < 0 || int(idx) >= len(issueRows) {
		return MountIssue{}, false
	}
	return issueRows[len(issueRows)-1-int(idx)], true
}
func issueClose() {
	if issueBusy {
		return
	}
	pEnable.Call(app.win, 1)
	pDestroy.Call(issueWin)
	issueWin = 0
	app.refreshMountIssueButton()
}
func issueProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		issueClose()
		return 0
	}
	if m == wmApp {
		issueBusy = false
		issueRefresh()
		set(issueState, <-issueResults)
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 920:
			if (w>>16)&0xffff == 1 {
				r, ok := issueSelection()
				pEnable.Call(issueCheck, 0)
				pEnable.Call(issueReview, 0)
				if ok && !issueBusy {
					if r.Remote != "" && r.Path != "" {
						pEnable.Call(issueCheck, 1)
					}
					if !r.Reviewed {
						pEnable.Call(issueReview, 1)
					}
				}
			}
			return 0
		case 921:
			r, ok := issueSelection()
			if !ok || r.Remote == "" || r.Path == "" || issueBusy {
				return 0
			}
			if say(h, Product, "仅向记录关联的已授权账户查询此文件当前状态，不修改、不删除。继续？", 0x34) != 6 {
				return 0
			}
			issueBusy = true
			pEnable.Call(issueCheck, 0)
			pEnable.Call(issueReview, 0)
			set(issueState, "正在只读核对远端…")
			go func() {
				ctx, c := context.WithTimeout(context.Background(), 20*time.Second)
				defer c()
				item, e := app.engine.remoteStat(ctx, r.Remote, r.Path)
				message := "无法确认远端状态，请检查授权与网络。"
				if e == nil {
					if item == nil {
						message = "当前远端未找到目标，仍须人工确认已核对；不证明过去的删除操作成功。"
					} else {
						message = "当前远端目标仍存在。先人工核对并安全卸载，然后在文件浏览单独确认删除。"
					}
				}
				issueResults <- message
				pPost.Call(h, wmApp, 0, 0)
			}()
			return 0
		case 922:
			r, ok := issueSelection()
			if !ok || r.Reviewed || issueBusy {
				return 0
			}
			if say(h, "人工核对异常", "仅在你已经检查实际云端、了解删除结果不明后标记已核对。不会自动删除或重试，不表示原删除成功；如果目标仍存在，可安全卸载后在文件浏览重新确认删除。确定已有人工核对？", 0x34) != 6 {
				return 0
			}
			if e := app.engine.issues.review(r.ID); e != nil {
				set(issueState, e.Error())
			} else {
				issueRefresh()
				set(issueState, "人工核对状态已保存，异常记录保留；未执行删除。")
				app.refreshMountIssueButton()
			}
			return 0
		case 923:
			issueClose()
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
func (g *gui) verifyMountIssueUI() int {
	g.mountIssueDialog()
	if issueWin == 0 || issueList == 0 || issueCheck == 0 || issueReview == 0 || g.issueButton == 0 {
		return 44
	}
	issueClose()
	return 0
}
