//go:build windows

package main

import (
	"context"
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var oauthWin, oauthLabel, oauthChoice, oauthEdit, oauthNext, oauthCancel, oauthHelp uintptr
var oauthRegistered, oauthBusy, oauthStopping bool
var oauthFlow *OAuthFlow
var oauthQuestion *OAuthQuestion
var oauthContext context.Context
var oauthCancelCtx context.CancelFunc
var oauthResults chan oauthUIResult
var oauthKind string

type oauthUIResult struct {
	flow              *OAuthFlow
	question          *OAuthQuestion
	err               error
	finished, cleaned bool
}

func (g *gui) oauthProvider(kind, label string) {
	if _, ok := interruptedOAuth(g.engine); ok {
		if say(g.win, "上次授权未完成", "清理上次中断的临时账号配置（不会删除云端文件），再重新授权？", 0x34) != 6 {
			return
		}
		g.task("清理中断授权…", func() func() {
			ctx, c := context.WithTimeout(context.Background(), 20*time.Second)
			defer c()
			e := cleanupInterruptedOAuth(ctx, g.engine)
			return func() {
				if e != nil {
					g.fail(e)
					return
				}
				g.oauthProvider(kind, label)
			}
		})
		return
	}
	cls := u("CloudMountOAuthWizard")
	if !oauthRegistered {
		c := wc{Size: uint32(unsafe.Sizeof(wc{})), Proc: syscall.NewCallback(oauthProc), Instance: g.inst, Background: 16, Class: cls}
		if r, _, _ := pRegister.Call(uintptr(unsafe.Pointer(&c))); r == 0 {
			return
		}
		oauthRegistered = true
	}
	parent := g.win
	w, _, _ := pCreate.Call(0, uintptr(unsafe.Pointer(cls)), ptr("授权云账户 · "+label), wsOverlapped, 0x80000000, 0x80000000, g.px(720), g.px(380), parent, 0, g.inst, 0)
	if w == 0 {
		return
	}
	oauthWin = w
	oauthKind = kind
	oauthFlow = nil
	oauthQuestion = nil
	oauthResults = make(chan oauthUIResult, 1)
	oauthBusy = false
	oauthStopping = false
	oauthContext, oauthCancelCtx = context.WithTimeout(context.Background(), 20*time.Minute)
	g.win = w
	g.label("1. 官方网页登录   2. 必要配置选择   3. 连接检查", 20, 18, 660, 35)
	oauthLabel = g.label("准备安全授权…", 20, 67, 660, 98)
	oauthChoice = g.control("COMBOBOX", "", 0x3|wsTabstop|wsVScroll, 20, 170, 660, 180, 850)
	oauthEdit = g.control("EDIT", "", wsBorder|wsTabstop|0x80, 20, 170, 660, 33, 851)
	oauthNext = g.control("BUTTON", "下一步", wsTabstop, 20, 240, 160, 43, 852)
	oauthHelp = g.control("BUTTON", "官方授权帮助", wsTabstop, 190, 240, 220, 43, 853)
	oauthCancel = g.control("BUTTON", "取消授权", wsTabstop, 430, 240, 240, 43, 854)
	g.win = parent
	pEnable.Call(parent, 0)
	pShow.Call(oauthChoice, 0)
	pShow.Call(oauthEdit, 0)
	pEnable.Call(oauthNext, 0)
	if g.testMode {
		return
	}
	pShow.Call(w, 1)
	pUpdate.Call(w)
	oauthBusy = true
	go func() {
		flow, err := newOAuthFlow(oauthContext, g.engine, kind, nil)
		if err != nil {
			oauthSend(oauthUIResult{err: err})
			return
		}
		q, err := flow.Step(oauthContext, nil, "", oauthOpenBrowser)
		oauthSend(oauthUIResult{flow: flow, question: &q, err: err})
	}()
}
func oauthOpenBrowser(raw string) error {
	if !validCallback(raw) {
		return fmt.Errorf("无效回调地址")
	}
	return openPath(raw)
}
func oauthSend(r oauthUIResult) { oauthResults <- r; pPost.Call(oauthWin, wmApp, 0, 0) }
func oauthRun(answer string) {
	q := oauthQuestion
	flow := oauthFlow
	oauthBusy = true
	pEnable.Call(oauthNext, 0)
	pShow.Call(oauthChoice, 0)
	pShow.Call(oauthEdit, 0)
	set(oauthEdit, "")
	set(oauthLabel, "当前阶段："+oauthPhase(q)+"。如打开官方网页登录，请完成授权后返回此窗口；可以随时取消。")
	go func() {
		next, e := flow.Step(oauthContext, q, answer, oauthOpenBrowser)
		oauthSend(oauthUIResult{flow: flow, question: &next, err: e})
	}()
}
func oauthStop() {
	if oauthStopping {
		return
	}
	oauthStopping = true
	oauthCancelCtx()
	set(oauthLabel, "正在停止官方授权并清理临时配置…")
	pEnable.Call(oauthNext, 0)
	pEnable.Call(oauthCancel, 0)
	if !oauthBusy {
		oauthClean()
	}
}
func oauthClean() {
	flow := oauthFlow
	if flow == nil {
		oauthClose()
		return
	}
	oauthBusy = true
	go func() { e := flow.Cancel(); oauthSend(oauthUIResult{flow: flow, err: e, cleaned: true}) }()
}
func oauthClose() {
	if oauthCancelCtx != nil {
		oauthCancelCtx()
	}
	set(oauthEdit, "")
	pEnable.Call(app.win, 1)
	pDestroy.Call(oauthWin)
	oauthWin = 0
	oauthFlow = nil
	oauthQuestion = nil
}
func oauthDisplay(q *OAuthQuestion) {
	o := q.Option
	if o == nil {
		set(oauthLabel, "服务商返回无法解析的选项。请取消后重试。")
		return
	}
	if o.Name == "config_is_local" {
		oauthRun("true")
		return
	}
	if strings.Contains(strings.ToLower(o.Name), "token") || (o.IsPassword && o.Name != "client_secret") {
		set(oauthLabel, "该后端要求额外专业授权步骤；为保护凭据已停止，不会显示或要求粘贴令牌。请取消。")
		return
	}
	title := "服务商需要你确认一个配置选项。"
	switch o.Name {
	case "config_shared_client_id":
		title = "Google 官方共享客户端正在退役：推荐选择 false（使用自己的 Google OAuth 客户端）；选择 true 可能失效。"
	case "client_id":
		title = "Google 需要你自己的 OAuth 客户端 ID。仅在已创建合法开发者项目时输入；可打开官方帮助。"
	case "client_secret":
		title = "请输入自己 Google OAuth 客户端的密钥。仅发送给本机已认证 rclone，不记录、不显示。"
	case "config_type":
		title = "请选择：个人和工作/学校 OneDrive 使用第一个选项。SharePoint 使用其他入口。"
	case "config_driveid":
		title = "选择你已经获得授权的 OneDrive 磁盘。"
	case "config_drive_ok":
		title = "已验证选中的 OneDrive 磁盘。确认使用该磁盘？选择否可返回重新选择。"
	case "config_team_drive":
		title = "选择是否使用 Google 共享云端硬盘。"
	default:
		if len(o.Help) > 0 && !strings.Contains(strings.ToLower(o.Help), "token") && !strings.Contains(strings.ToLower(o.Help), "secret") && !strings.Contains(o.Help, "http://") && !strings.Contains(o.Help, "https://") {
			title = o.Help
			if len([]rune(title)) > 160 {
				title = string([]rune(title)[:160])
			}
		}
	}
	set(oauthLabel, title)
	if len(o.Examples) > 0 {
		vals := []string{}
		sel := ""
		for _, x := range o.Examples {
			v := x.Help
			if o.Name == "config_shared_client_id" {
				if x.Value == "false" {
					v = "使用自建 Google OAuth 客户端（推荐）"
				} else if x.Value == "true" {
					v = "继续使用共享客户端（可能失效）"
				}
			} else if o.Name == "config_type" {
				v = map[string]string{"onedrive": "OneDrive（个人、工作或学校）", "sharepoint": "SharePoint 根站点", "url": "SharePoint 站点名称或网址", "search": "搜索 SharePoint 站点", "driveid": "高级：手动输入 Drive ID", "siteid": "高级：手动输入 Site ID", "path": "高级：SharePoint 相对路径"}[x.Value]
			} else if o.Type == "bool" {
				if x.Value == "true" {
					v = "是"
				} else if x.Value == "false" {
					v = "否"
				}
			}
			if v == "" {
				v = x.Value
			}
			if len([]rune(v)) > 100 {
				v = string([]rune(v)[:100])
			}
			vals = append(vals, v)
			if x.Value == fmt.Sprint(o.Default) {
				sel = v
			}
		}
		combo(oauthChoice, vals, sel)
		// Select by actual index, even when multiple drive labels coincide.
		for i, x := range o.Examples {
			if x.Value == fmt.Sprint(o.Default) {
				send(oauthChoice, cbSetSel, uintptr(i), 0)
				break
			}
		}
		pShow.Call(oauthChoice, 5)
	} else {
		set(oauthEdit, "")
		if o.IsPassword || o.Name == "client_secret" {
			send(oauthEdit, 0xCC, '*', 0)
		} else {
			send(oauthEdit, 0xCC, 0, 0)
		}
		if o.Default != nil && o.Name != "client_secret" {
			set(oauthEdit, fmt.Sprint(o.Default))
		}
		pShow.Call(oauthEdit, 5)
	}
	pEnable.Call(oauthNext, 1)
}
func oauthProc(h, m, w, l uintptr) uintptr {
	if m == wmClose {
		oauthStop()
		return 0
	}
	if m == wmApp {
		r := <-oauthResults
		oauthBusy = false
		if r.flow != nil {
			oauthFlow = r.flow
		}
		if r.cleaned {
			e := r.err
			oauthClose()
			if e != nil {
				app.fail(e)
			}
			return 0
		}
		if oauthStopping {
			oauthClean()
			return 0
		}
		if r.finished {
			e := r.err
			name := oauthFlow.Name
			oauthClose()
			app.refreshSelect(name)
			if e != nil {
				say(app.win, Product, e.Error(), 0x30)
			} else {
				say(app.win, "授权成功", "云盘根目录已连接。下一步请选择盘符与目录，默认只读。", 0x40)
				app.showPage(1)
				set(app.path, "")
				send(app.readonly, bmSetCheck, 1, 0)
				app.refreshDrives()
			}
			return 0
		}
		if r.err != nil {
			if r.question != nil && r.question.State != "" && r.question.Option != nil {
				oauthQuestion = r.question
				oauthDisplay(r.question)
				set(oauthLabel, r.err.Error()+"；可修改选择重试，或取消。")
			} else {
				set(oauthLabel, r.err.Error()+"；请取消并重试。")
				pEnable.Call(oauthNext, 0)
			}
			return 0
		}
		oauthQuestion = r.question
		if r.question == nil {
			set(oauthLabel, "服务商未返回有效状态，请取消。")
			return 0
		}
		if r.question.State == "" {
			oauthBusy = true
			set(oauthLabel, "正在检查已授权云盘根目录…")
			go func() {
				ctx, c := context.WithTimeout(context.Background(), 25*time.Second)
				defer c()
				e := oauthFlow.Complete(ctx)
				oauthSend(oauthUIResult{flow: oauthFlow, err: e, finished: true})
			}()
			return 0
		}
		oauthDisplay(r.question)
		return 0
	}
	if m == wmCommand {
		switch w & 0xffff {
		case 854:
			oauthStop()
			return 0
		case 853:
			links := map[string]string{"onedrive": "https://rclone.org/onedrive/", "drive": "https://rclone.org/drive/#making-your-own-client-id", "dropbox": "https://rclone.org/dropbox/"}
			_ = openPath(links[oauthKind])
			return 0
		case 852:
			if oauthBusy || oauthQuestion == nil || oauthQuestion.Option == nil {
				return 0
			}
			o := oauthQuestion.Option
			answer := ""
			if len(o.Examples) > 0 {
				i := int32(send(oauthChoice, cbGetSel, 0, 0))
				if i < 0 || int(i) >= len(o.Examples) {
					return 0
				}
				answer = o.Examples[i].Value
			} else {
				answer = textOf(oauthEdit)
			}
			if e := validateOAuthAnswer(o, answer); e != nil {
				say(h, Product, e.Error(), 0x30)
				return 0
			}
			oauthRun(answer)
			return 0
		}
	}
	r, _, _ := pDef.Call(h, m, w, l)
	return r
}
