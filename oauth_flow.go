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
func (f *OAuthFlow) Step(ctx context.Context, prior *OAuthQuestion, answer string, browser func(string)) (OAuthQuestion, error) {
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
		return out, errors.New("无法启动官方授权步骤")
	}
	f.job = j.ID
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	opened := false
	for {
		select {
		case <-ctx.Done():
			return out, errors.New("授权已取消或超时")
		case <-tick.C:
			var s struct {
				Finished, Success bool
				Output            OAuthQuestion
			}
			if err := f.rc.Call(ctx, "job/status", map[string]any{"jobid": f.job}, &s); err != nil {
				return out, errors.New("授权状态查询失败")
			}
			if s.Finished {
				f.job = 0
				if !s.Success {
					return out, errors.New("服务商授权未完成，请重试或核对网络")
				}
				if s.Output.Error != "" {
					return out, errors.New("官方后端报告配置失败，请重试")
				}
				return s.Output, nil
			}
			if !opened && browser != nil {
				var status struct{ Status, AuthURL string }
				if f.rc.Call(ctx, "config/oauthstatus", nil, &status) == nil && status.Status == "running" && validCallback(status.AuthURL) {
					opened = true
					browser(status.AuthURL)
				}
			}
		}
	}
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
		return errors.New("授权配置已保存，但根目录连接未确认，请重试连接。")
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
