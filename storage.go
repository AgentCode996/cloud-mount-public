package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"strings"
)

type StorageConfig struct{ Kind, Name, Endpoint, User, Secret, Region string }

func storageParameters(s StorageConfig) (map[string]string, error) {
	if !validName(s.Name) {
		return nil, errors.New("请输入有效配置名。")
	}
	if strings.ContainsAny(s.User+s.Secret, "\x00\r\n") {
		return nil, errors.New("授权凭据含控制字符。")
	}
	if s.Kind == "smb" {
		host := strings.TrimSpace(s.Endpoint)
		if host == "" || strings.ContainsAny(host, "/\\:@?# \x00\r\n") {
			return nil, errors.New("SMB 请输入服务器主机名或 IPv4，不含共享目录和端口。")
		}
		if s.User == "" || s.Secret == "" {
			return nil, errors.New("填写已授权的 SMB 用户和密码。")
		}
		return map[string]string{"host": host, "user": s.User, "pass": s.Secret, "port": "445"}, nil
	}
	if s.Kind == "s3" {
		u, e := url.Parse(s.Endpoint)
		if e != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Path != "" && u.Path != "/" {
			return nil, errors.New("S3 请输入可信 HTTPS 服务端点，不含桶路径或凭据。")
		}
		loop := net.ParseIP(u.Hostname())
		if u.Scheme != "https" && (u.Scheme != "http" || loop == nil || !loop.IsLoopback()) {
			return nil, errors.New("S3 远程地址仅接受 HTTPS。")
		}
		if s.User == "" || s.Secret == "" {
			return nil, errors.New("填写已授权的 S3 Access Key 和 Secret Key。")
		}
		region := strings.TrimSpace(s.Region)
		if region == "" {
			region = "us-east-1"
		}
		if strings.ContainsAny(region, " /\\:\x00\r\n") {
			return nil, errors.New("无效区域。")
		}
		return map[string]string{"provider": "Other", "env_auth": "false", "access_key_id": s.User, "secret_access_key": s.Secret, "endpoint": u.String(), "region": region, "force_path_style": "true"}, nil
	}
	return nil, errors.New("此配置类型不受支持。")
}
func (e *Engine) ConfigureStorage(ctx context.Context, s StorageConfig) error {
	params, err := storageParameters(s)
	if err != nil {
		return err
	}
	r, err := e.Remotes(ctx)
	if err != nil {
		return err
	}
	for _, x := range r {
		if strings.EqualFold(x, s.Name) {
			return errors.New("配置名已存在，不覆盖。")
		}
	}
	if err = e.Start(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.active) > 0 {
		return errors.New("请先安全卸载当前挂载。")
	}
	if err = e.rc.Call(ctx, "config/create", map[string]any{"name": s.Name, "type": s.Kind, "parameters": params, "opt": map[string]any{"obscure": true, "nonInteractive": true, "noOutput": true}}, nil); err != nil {
		return errors.New("配置保存未确认。请核对输入和引擎支持。")
	}
	return nil
}
