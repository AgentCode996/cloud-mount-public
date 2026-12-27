package main

import (
	"context"
	"crypto/tls"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type DAVPreset int

const (
	DAVOpenList DAVPreset = iota
	DAVNutstore
	DAVGeneric
)
const nutstoreDAV = "https://dav.jianguoyun.com/dav/"
const openListDefault = "http://127.0.0.1:5244"

func normalizeDAV(p DAVPreset, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if p == DAVNutstore {
		if raw != "" && raw != nutstoreDAV && raw != strings.TrimSuffix(nutstoreDAV, "/") {
			return "", errors.New("坚果云预设只能使用官方 WebDAV 地址。")
		}
		return nutstoreDAV, nil
	}
	if p == DAVOpenList && raw == "" {
		raw = openListDefault
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.Opaque != "" {
		return "", errors.New("请输入有效服务器地址，不含账号密码、查询参数或片段。")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if p != DAVOpenList && p != DAVGeneric {
		return "", errors.New("请选择服务类型。")
	}
	if scheme == "http" && p == DAVOpenList {
		// Only exact loopback, not LAN IPs, arbitrary domains or DNS resolution.
		if host == "localhost" {
			port := u.Port()
			u.Host = "127.0.0.1"
			if port != "" {
				u.Host += ":" + port
			}
		} else if host != "127.0.0.1" && host != "::1" {
			return "", errors.New("仅本机 127.0.0.1/localhost OpenList 可用 HTTP，远程服务器必须 HTTPS。")
		}
	} else if scheme != "https" {
		return "", errors.New("远程或通用 WebDAV 必须使用 HTTPS。")
	}
	u.Scheme = scheme
	if strings.ContainsAny(u.Path, "\\\x00\r\n") || strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") || strings.Contains(strings.ToLower(u.EscapedPath()), "%5c") {
		return "", errors.New("地址路径包含不安全字符。")
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == "." || seg == ".." {
			return "", errors.New("地址不能含相对目录。")
		}
	}
	if p == DAVOpenList {
		path := strings.TrimRight(u.Path, "/")
		if strings.HasSuffix(path, "/@manage") {
			path = strings.TrimSuffix(path, "/@manage")
		}
		if !strings.HasSuffix(path, "/dav") && !strings.Contains(path, "/dav/") {
			path += "/dav"
		}
		u.Path = path + "/"
		u.RawPath = ""
	}
	return u.String(), nil
}
func openListManagement(raw string) (string, error) {
	s, err := normalizeDAV(DAVOpenList, raw)
	if err != nil {
		return "", err
	}
	u, _ := url.Parse(s)
	prefix := strings.SplitN(u.Path, "/dav/", 2)[0]
	u.Path = strings.TrimRight(prefix, "/") + "/@manage"
	u.RawPath = ""
	return u.String(), nil
}
func davHelp(p DAVPreset) string {
	switch p {
	case DAVOpenList:
		return "https://openlistteam.github.io/OpenList-Docs/guide/advanced/webdav"
	case DAVNutstore:
		return "https://help.jianguoyun.com/?p=2622"
	default:
		return "https://rclone.org/webdav/"
	}
}
func newDAVTestClient() *http.Client {
	return &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func testDAV(ctx context.Context, p DAVPreset, endpoint, user, pass string) error {
	c := newDAVTestClient()
	defer c.CloseIdleConnections()
	return testDAVWithClient(ctx, c, p, endpoint, user, pass)
}
func testDAVWithClient(ctx context.Context, c *http.Client, p DAVPreset, endpoint, user, pass string) error {
	u, err := normalizeDAV(p, endpoint)
	if err != nil {
		return err
	}
	// Depth zero, only resourcetype; no files listed and nothing written.
	makeReq := func() (*http.Request, error) {
		body := strings.NewReader(`<?xml version="1.0"?><d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`)
		req, err := http.NewRequestWithContext(ctx, "PROPFIND", u, body)
		if err != nil {
			return nil, errors.New("无法建立连接请求。")
		}
		req.Header.Set("Depth", "0")
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
		if user != "" || pass != "" {
			req.SetBasicAuth(user, pass)
		}
		return req, nil
	}
	res, err := readWithBackoff(ctx, c, makeReq)
	if err != nil {
		return errors.New("连接未成功，检查服务是否启动、网络及 HTTPS 证书。")
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return errors.New("服务器拒绝授权，请核对账号、应用密码和 WebDAV 读取权限。")
	}
	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return errors.New("服务器要求跳转；出于保护凭据的考虑已拒绝，请填写最终 WebDAV 地址。")
	}
	if res.StatusCode != 207 {
		return fmt.Errorf("服务器未返回 WebDAV 多状态响应（HTTP %d），请核对 /dav/ 地址。", res.StatusCode)
	}
	var output struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Status string `xml:"status"`
			Props  []struct {
				Status   string `xml:"status"`
				Property struct {
					Resource struct {
						Collection *struct{} `xml:"collection"`
					} `xml:"resourcetype"`
				} `xml:"prop"`
			} `xml:"propstat"`
		} `xml:"response"`
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1048577))
	if err != nil || len(data) > 1048576 || xml.Unmarshal(data, &output) != nil {
		return errors.New("WebDAV 响应格式无法确认。")
	}
	for _, r := range output.Responses {
		for _, prop := range r.Props {
			if strings.Contains(prop.Status, " 200 ") && prop.Property.Resource.Collection != nil {
				return nil
			}
		}
	}
	return errors.New("WebDAV 返回响应，但未确认根目录可读，请检查权限。")
}
