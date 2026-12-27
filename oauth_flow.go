package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type OAuthExample struct{ Value, Help string }
type OAuthOption struct {
	Name, Help, Type                string
	Default                         any
	Examples                        []OAuthExample
	Required, IsPassword, Exclusive bool
}
type OAuthQuestion struct {
	State  string
	Option *OAuthOption
	Error  string
}
type OAuthFlow struct {
	engine             *Engine
	rc                 RC
	Name, Kind, marker string
	job                int
	created            bool
	Params             map[string]string
}

func oauthName(kind string) (string, error) {
	prefix := map[string]string{"onedrive": "OneDrive", "drive": "GoogleDrive", "dropbox": "Dropbox"}[kind]
	if prefix == "" {
		return "", errors.New("不支持的授权服务")
	}
	b := make([]byte, 6)
	if _, e := rand.Read(b); e != nil {
		return "", e
	}
	return prefix + "-" + hex.EncodeToString(b), nil
}
func newOAuthFlow(ctx context.Context, e *Engine, kind string, params map[string]string) (*OAuthFlow, error) {
	if len(e.Profiles()) > 0 {
		return nil, errors.New("先安全卸载当前盘符")
	}
	name, err := oauthName(kind)
	if err != nil {
		return nil, err
	}
	rs, err := e.Remotes(ctx)
	if err != nil {
		return nil, err
	}
	for _, n := range rs {
		if strings.EqualFold(n, name) {
			return nil, errors.New("配置名称冲突，请重试")
		}
	}
	if err = e.Start(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	rc := e.rc
	e.mu.Unlock()
	marker := filepath.Join(filepath.Dir(e.Config), "oauth-pending.json")
	f, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, errors.New("此前授权可能未完成。请先清理中断授权。")
	}
	if err = json.NewEncoder(f).Encode(map[string]string{"name": name, "kind": kind}); err != nil {
		f.Close()
		os.Remove(marker)
		return nil, err
	}
	if err = f.Close(); err != nil {
		os.Remove(marker)
		return nil, err
	}
	if params == nil {
		params = map[string]string{}
	}
	return &OAuthFlow{engine: e, rc: rc, Name: name, Kind: kind, marker: marker, Params: params}, nil
}
func validCallback(raw string) bool {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.Path != "/auth" || u.Port() == "" {
		return false
	}
	return u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"
}
func (f *OAuthFlow) Step(ctx context.Context, prior *OAuthQuestion, answer string, browser func(string) error) (OAuthQuestion, error) {
	var out OAuthQuestion
	opt := map[string]any{"nonInteractive": true}
	params := map[string]any{"name": f.Name, "parameters": f.Params, "opt": opt, "_async": true}
	method := "config/create"
	if prior == nil {
		params["type"] = f.Kind
		f.created = true
	} else {
		if prior.State == "" || prior.Option == nil {
			return out, errors.New("授权状态无效")
		}
		if err := validateOAuthAnswer(prior.Option, answer); err != nil {
			return out, err
		}
		method = "config/update"
		opt["continue"] = true
		opt["state"] = prior.State
		opt["result"] = answer
	}
	var j struct {
		ID int `json:"jobid"`
	}
	if err := f.rc.Call(ctx, method, params, &j); err != nil || j.ID < 1 {
		return out, oauthDiagnostic(oauthPhase(prior), errText(err), "启动后台任务失败")
	}
	f.job = j.ID
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	opened := false
	pollErrors := 0
	for {
		select {
		case <-ctx.Done():
			return out, oauthDiagnostic(oauthPhase(prior), errText(ctx.Err()), "授权已取消或超时")
		case <-tick.C:
			var s struct {
				Finished, Success bool
				Error             string
				Output            OAuthQuestion
			}
			if err := f.rc.Call(ctx, "job/status", map[string]any{"jobid": f.job}, &s); err != nil {
				pollErrors++
				if pollErrors < 3 && ctx.Err() == nil {
					continue
				}
				return out, oauthDiagnostic(oauthPhase(prior), errText(err), "查询后台任务失败")
			}
			pollErrors = 0
			if s.Finished {
				f.job = 0
				if !s.Success {
					return out, oauthDiagnostic(oauthPhase(prior), s.Error, "服务商后台任务失败")
				}
				if s.Output.Error != "" {
					return s.Output, oauthDiagnostic(oauthPhase(prior), s.Output.Error, "服务商配置失败")
				}
				return s.Output, nil
			}
			if !opened && browser != nil {
				var status struct{ Status, AuthURL string }
				if f.rc.Call(ctx, "config/oauthstatus", nil, &status) == nil && status.Status == "running" && validCallback(status.AuthURL) {
					opened = true
					if err := browser(status.AuthURL); err != nil {
						return out, oauthDiagnostic(oauthPhase(prior), "", "无法打开默认浏览器，请检查 Windows 默认浏览器设置")
					}
				}
			}
		}
	}
}

// Only static Chinese categories are allowed into the UI. Backend errors can
// contain OAuth tokens, private tenant URLs, drive IDs and account addresses.
func errText(e error) string {
	if e != nil {
		return e.Error()
	}
	return ""
}
func oauthPhase(q *OAuthQuestion) string {
	if q == nil || q.Option == nil {
		return "初始化"
	}
	switch q.Option.Name {
	case "config_is_local":
		return "网页登录及令牌交换"
	case "config_type":
		return "查询授权磁盘"
	case "config_driveid", "config_driveid_fixed":
		return "验证选中磁盘"
	case "config_drive_ok":
		return "确认磁盘配置"
	case "config_site_url", "config_siteid", "config_site", "config_search_term", "config_sharepoint_url":
		return "查询 SharePoint"
	case "client_id", "client_secret", "config_shared_client_id":
		return "客户端配置"
	default:
		return "服务商配置"
	}
}
func oauthDiagnostic(phase, raw, fallback string) error {
	s := strings.ToLower(raw)
	reason := fallback
	switch {
	case strings.Contains(s, "aadsts65001"), strings.Contains(s, "aadsts90094"), strings.Contains(s, "aadsts65005"), strings.Contains(s, "consent_required"), strings.Contains(s, "admin consent"):
		reason = "微软组织权限或管理员同意限制，请联系组织管理员或检查合法客户端权限"
	case strings.Contains(s, "aadsts50076"), strings.Contains(s, "aadsts50079"), strings.Contains(s, "interaction_required"):
		reason = "微软账户要求额外身份验证，请在官方网页登录完成验证"
	case strings.Contains(s, "aadsts700016"), strings.Contains(s, "aadsts7000215"), strings.Contains(s, "invalid_client"), strings.Contains(s, "unauthorized_client"):
		reason = "官方 OAuth 客户端被拒绝或配置不匹配，请核对官方客户端及租户配置"
	case strings.Contains(s, "aadsts50011"), strings.Contains(s, "redirect_uri_mismatch"):
		reason = "OAuth 回调地址不匹配，请核对官方客户端注册配置"
	case strings.Contains(s, "access_denied"), strings.Contains(s, "accessdenied"), strings.Contains(s, "authorization_requestdenied"), strings.Contains(s, "403"), strings.Contains(s, "forbidden"):
		reason = "服务商拒绝授权或目录访问，请核对账户权限"
	case strings.Contains(s, "invalid_grant"), strings.Contains(s, "invalidauthenticationtoken"), strings.Contains(s, "401"), strings.Contains(s, "unauthorized"):
		reason = "令牌兑换或认证失败，请重新完成官方授权"
	case strings.Contains(s, "x509"), strings.Contains(s, "certificate"), strings.Contains(s, "tls handshake"):
		reason = "TLS 证书或安全连接失败，请检查系统日期、证书和网络；不要关闭证书校验"
	case strings.Contains(s, "no such host"), strings.Contains(s, "dial tcp"), strings.Contains(s, "connection refused"), strings.Contains(s, "connection reset"), strings.Contains(s, "network is unreachable"), strings.Contains(s, "proxyconnect"):
		reason = "网络或 DNS 连接失败，请检查微软/服务商网络可达性和系统代理"
	case strings.Contains(s, "deadline exceeded"), strings.Contains(s, "timeout"), strings.Contains(s, "timed out"):
		reason = "连接或授权等待超时，请检查网络后重试"
	case strings.Contains(s, "context canceled"), strings.Contains(s, "cancelled"), strings.Contains(s, "canceled"):
		reason = "授权已取消"
	case strings.Contains(s, "429"), strings.Contains(s, "throttl"), strings.Contains(s, "too many requests"):
		reason = "请求过多，服务商限流，请稍后重试"
	case strings.Contains(s, "no drives found"), strings.Contains(s, "itemnotfound"):
		reason = "未找到已开通或可访问的云盘，请先在官方网页确认 OneDrive 已初始化"
	case strings.Contains(s, "failed to query available drives"), strings.Contains(s, "failed to query root"):
		reason = "无法查询已授权磁盘或根目录；请核对网络、账户类型及磁盘权限"
	}
	return fmt.Errorf("授权阶段：%s\n原因：%s", phase, reason)
}
func validateOAuthAnswer(o *OAuthOption, answer string) error {
	if len(answer) > 2048 || strings.ContainsAny(answer, "\x00\r\n") {
		return errors.New("授权选项格式无效")
	}
	if o.Name != "client_secret" && (o.IsPassword || strings.Contains(strings.ToLower(o.Name), "token") || strings.Contains(strings.ToLower(o.Name), "secret")) {
		return errors.New("该服务要求专业凭据设置，不能在此授权流程中继续")
	}
	if o.Exclusive || o.Type == "bool" {
		for _, x := range o.Examples {
			if x.Value == answer {
				return nil
			}
		}
		return errors.New("请选择服务商提供的选项")
	}
	if o.Required && answer == "" {
		return errors.New("此选项必须选择")
	}
	return nil
}
func (f *OAuthFlow) Complete(ctx context.Context) error {
	if f.job != 0 {
		return errors.New("授权仍未结束")
	}
	if err := os.Remove(f.marker); err != nil {
		return errors.New("授权配置已保存，但授权记录清理失败；请刷新核对")
	}
	if err := f.engine.TestSavedRemote(ctx, f.Name); err != nil {
		var failure *rcFailure
		if errors.As(err, &failure) {
			return fmt.Errorf("授权配置已保存，但根目录连接未确认；请在账户列表重试连接。\n%s", failure.category)
		}
		return oauthDiagnostic("根目录连接检查", errText(err), "授权配置已保存，但根目录连接未确认；请在账户列表重试连接")
	}
	return nil
}
func (f *OAuthFlow) Cancel() error {
	ctx, c := context.WithTimeout(context.Background(), 15*time.Second)
	defer c()
	if f.job != 0 {
		_ = f.rc.Call(ctx, "config/oauthstop", nil, nil)
		_ = f.rc.Call(ctx, "job/stop", map[string]any{"jobid": f.job}, nil)
		done := false
		for i := 0; i < 20; i++ {
			var s struct{ Finished bool }
			if f.rc.Call(ctx, "job/status", map[string]any{"jobid": f.job}, &s) == nil && s.Finished {
				done = true
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if !done {
			if err := f.engine.Close(ctx); err != nil {
				return errors.New("无法确认后台授权已停止；保留中断记录")
			}
			if err := f.engine.Start(ctx); err != nil {
				return errors.New("授权清理需要重启本工具")
			}
			f.engine.mu.Lock()
			f.rc = f.engine.rc
			f.engine.mu.Unlock()
		}
		f.job = 0
	}
	if f.created {
		if err := f.rc.Call(ctx, "config/delete", map[string]any{"name": f.Name}, nil); err != nil {
			return errors.New("授权已停止，但未确认删除临时配置")
		}
	}
	if err := os.Remove(f.marker); err != nil && !os.IsNotExist(err) {
		return errors.New("临时授权记录未清除")
	}
	return nil
}
func interruptedOAuth(e *Engine) (string, bool) {
	b, err := os.ReadFile(filepath.Join(filepath.Dir(e.Config), "oauth-pending.json"))
	if err != nil || len(b) > 4096 {
		return "", false
	}
	var x map[string]string
	if json.Unmarshal(b, &x) != nil || !validName(x["name"]) {
		return "", false
	}
	prefix := map[string]string{"onedrive": "OneDrive-", "drive": "GoogleDrive-", "dropbox": "Dropbox-"}[x["kind"]]
	if prefix == "" || !strings.HasPrefix(x["name"], prefix) {
		return "", false
	}
	return x["name"], true
}
func cleanupInterruptedOAuth(ctx context.Context, e *Engine) error {
	name, ok := interruptedOAuth(e)
	if !ok {
		return errors.New("未找到有效中断授权记录")
	}
	if len(e.Profiles()) > 0 {
		return errors.New("先卸载盘符")
	}
	if err := e.Start(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := e.rc.Call(ctx, "config/delete", map[string]any{"name": name}, nil); err != nil {
		return fmt.Errorf("未确认清理中断授权配置")
	}
	return os.Remove(filepath.Join(filepath.Dir(e.Config), "oauth-pending.json"))
}
