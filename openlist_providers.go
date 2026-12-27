package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type gatewayProvider struct {
	Label, Driver, Prefix, Guide, Description string
	Enabled                                   bool
}

var gatewayProviders = []gatewayProvider{
	{"百度网盘", "BaiduNetdisk", "Baidu", "https://doc.oplist.org/guide/drivers/baidu", "使用百度开放平台正规授权，OpenList 选择 BaiduNetdisk，下载方式仅 official；不得用 crack 或用户代理绕限。", true},
	{"夸克网盘", "QuarkOpen", "Quark", "https://doc.oplist.org/guide/drivers/quark", "仅 QuarkOpen 开放平台授权；需要合法客户端身份/刷新凭据。旧 Cookie/TV 方式不提供。", true},
	{"115 网盘", "115 Open", "115", "https://doc.oplist.org/guide/drivers/115_open", "选择 115 Open 开放平台，按官方文档网页登录/扫码并授权，不使用 Cookie 抓取。", true},
	{"123 云盘", "123 Open", "123", "https://doc.oplist.org/guide/drivers/123_open", "需要自行获批的 123 开放平台开发者密钥；按官方文档配置。", true},
	{"光鸭云盘", "GuangYaPan", "GuangYa", "https://www.guangyapan.com/", "本版本可见的 OpenList 驱动并非已获批准的光鸭开放平台 Device Code；待官方合作权限，不提供绕过登录。", false},
	{"UC 网盘", "", "UC", "", "当前旧驱动使用逆向方式，未验证正规开放授权；暂不提供。", false},
	{"迅雷云盘", "", "Thunder", "", "当前旧驱动使用逆向接口，未验证正规开放授权；暂不提供。", false},
}

type gatewayStorage struct{ MountPath, Driver string }

func providerStorageEndpoint(m *OpenListManager, mount string) (string, error) {
	if !strings.HasPrefix(mount, "/") || mount == "/" || strings.ContainsAny(mount, "\\\x00\r\n") {
		return "", errors.New("不安全的储存目录")
	}
	for _, seg := range strings.Split(strings.TrimPrefix(mount, "/"), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("不安全的储存目录")
		}
	}
	u, _ := url.Parse(m.URL())
	u.Path = "/dav" + mount
	return normalizeDAV(DAVOpenList, u.String())
}
func (m *OpenListManager) authorizedStorages(ctx context.Context, p gatewayProvider, password string) ([]gatewayStorage, error) {
	if !m.Running() || !p.Enabled || p.Driver == "" || password == "" {
		return nil, errors.New("需要已启动的本机服务和合法管理授权")
	}
	c := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer c.CloseIdleConnections()
	b, _ := json.Marshal(map[string]string{"username": "admin", "password": password})
	req, e := http.NewRequestWithContext(ctx, "POST", m.URL()+"/api/auth/login", bytes.NewReader(b))
	if e != nil {
		return nil, errors.New("本机管理登录无法建立")
	}
	req.Header.Set("Content-Type", "application/json")
	res, e := c.Do(req)
	if e != nil {
		return nil, errors.New("本机 OpenList 管理登录失败")
	}
	var auth struct {
		Code int
		Data struct{ Token string }
	}
	e = json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&auth)
	res.Body.Close()
	if e != nil || res.StatusCode != 200 || auth.Code != 200 || auth.Data.Token == "" {
		return nil, errors.New("本机 admin 管理密码不正确，未连接")
	}
	found := []gatewayStorage{}
	for page := 1; page <= 10; page++ {
		req, e = http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/api/admin/storage/list?page=%d&per_page=100", m.URL(), page), nil)
		if e != nil {
			return nil, errors.New("本机储存列表请求失败")
		}
		req.Header.Set("Authorization", auth.Data.Token)
		res, e = readWithBackoff(ctx, c, func() (*http.Request, error) { return req.Clone(ctx), nil })
		if e != nil {
			return nil, errors.New("本机储存列表连接失败")
		}
		var data struct {
			Code int
			Data struct {
				Total   int
				Content []struct {
					MountPath                string `json:"mount_path"`
					Driver, Status, Addition string
					Disabled                 bool
				}
			}
		}
		e = json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&data)
		res.Body.Close()
		if e != nil || res.StatusCode != 200 || data.Code != 200 {
			return nil, errors.New("本机储存列表读取失败")
		}
		for _, s := range data.Data.Content {
			if s.Disabled || s.Driver != p.Driver || !strings.EqualFold(s.Status, "work") {
				continue
			}
			if p.Driver == "BaiduNetdisk" {
				var opt struct {
					Mode string `json:"download_api"`
				}
				if json.Unmarshal([]byte(s.Addition), &opt) != nil || opt.Mode != "official" {
					continue
				}
			}
			if _, e := providerStorageEndpoint(m, s.MountPath); e != nil {
				continue
			}
			found = append(found, gatewayStorage{MountPath: s.MountPath, Driver: s.Driver})
		}
		if len(data.Data.Content) == 0 || page*100 >= data.Data.Total {
			break
		}
	}
	if len(found) == 0 {
		return nil, errors.New("尚未发现该服务的已授权可用储存。请在官方管理页正确选择该开放平台驱动并完成合法授权，保存成功后回来重试。")
	}
	return found, nil
}
