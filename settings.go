package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type DAVMeta struct {
	Preset   DAVPreset `json:"preset"`
	Endpoint string    `json:"endpoint"`
}

type Settings struct {
	Theme       string             `json:"theme,omitempty"`
	DAV         map[string]DAVMeta `json:"managed_dav,omitempty"`
	UpdateURL   string             `json:"update_url,omitempty"`
	AutoMount   *Profile           `json:"login_readonly_mount,omitempty"`
	AutoMounts  []Profile          `json:"login_readonly_mounts,omitempty"`
	BackupPlans []BackupPlan       `json:"backup_plans,omitempty"`
	Limits      TransferLimits     `json:"transfer_limits"`
}

func loadSettings(path string) (Settings, error) {
	var s Settings
	b, e := readBoundedFile(path, 2<<20)
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil {
		return s, e
	}
	e = json.Unmarshal(b, &s)
	if e != nil {
		return Settings{}, e
	}
	if s.AutoMount != nil && !s.AutoMount.ReadOnly {
		s.AutoMount = nil
	}
	s.AutoMounts = filterRestores(s.AutoMounts)
	s.Limits = s.Limits.effective()
	if len(s.BackupPlans) > 20 {
		s.BackupPlans = nil
	} else {
		seen := map[string]bool{}
		valid := []BackupPlan{}
		for _, p := range s.BackupPlans {
			if validateBackup(p) == nil && !seen[p.ID] {
				valid = append(valid, p)
				seen[p.ID] = true
			}
		}
		s.BackupPlans = valid
	}
	if s.Theme != "light" && s.Theme != "dark" {
		s.Theme = ""
	}
	return s, nil
}
func saveSettings(path string, s Settings) error {
	if s.AutoMount != nil && !s.AutoMount.ReadOnly {
		return errors.New("自动恢复仅允许只读云盘。")
	}
	if len(filterRestores(s.AutoMounts)) != len(s.AutoMounts) {
		return errors.New("自动恢复仅允许不同盘符的合法只读配置。")
	}
	if len(s.BackupPlans) > 20 {
		return errors.New("最多保存20个备份计划。")
	}
	seen := map[string]bool{}
	for _, p := range s.BackupPlans {
		if validateBackup(p) != nil || seen[p.ID] {
			return errors.New("备份计划格式异常")
		}
		seen[p.ID] = true
	}
	s.Limits = s.Limits.effective()
	// Refuse to overwrite an unreadable/corrupted prior configuration. A
	// recovery or explicit repair can preserve that original separately.
	if old, err := readBoundedFile(path, 2<<20); err == nil {
		var prior Settings
		if json.Unmarshal(old, &prior) != nil {
			return errors.New("原配置无法解析，未覆盖；请保留原文件并修复")
		}
	} else if !os.IsNotExist(err) {
		return errors.New("原配置无法完整读取，未覆盖")
	}
	return atomicWriteJSON(path, "settings", s)
}

type ReleaseManifest struct {
	Version string `json:"version"`
	Notes   string `json:"notes"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
}

func secureURL(raw string) (*url.URL, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("仅接受无内嵌凭据的 HTTPS 地址。")
	}
	return u, nil
}
func parseVersion(s string) ([3]int, error) {
	var v [3]int
	a := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(a) != 3 {
		return v, errors.New("无效版本号")
	}
	for i, x := range a {
		n, e := strconv.Atoi(x)
		if e != nil || n < 0 || n > 999999 || strconv.Itoa(n) != x {
			return v, errors.New("无效版本号")
		}
		v[i] = n
	}
	return v, nil
}
func newer(v, current string) (bool, error) {
	a, e := parseVersion(v)
	if e != nil {
		return false, e
	}
	b, e := parseVersion(current)
	if e != nil {
		return false, e
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i], nil
		}
	}
	return false, nil
}

const maxReleaseSize int64 = 512 << 20

func validateManifest(m ReleaseManifest) error {
	if _, e := parseVersion(m.Version); e != nil {
		return e
	}
	u, e := secureURL(m.URL)
	if e != nil {
		return e
	}
	if !strings.HasSuffix(strings.ToLower(u.Path), ".zip") {
		return errors.New("发行包必须为 ZIP。")
	}
	b, e := hex.DecodeString(m.SHA256)
	if e != nil || len(b) != 32 {
		return errors.New("发行清单缺少有效 SHA-256。")
	}
	if m.Size < 1 || m.Size > maxReleaseSize {
		return errors.New("发行包大小无效或超出限制。")
	}
	if len(m.Notes) > 8192 {
		return errors.New("发行说明过长。")
	}
	return nil
}
func updateClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("禁止不安全跳转。")
		}
		return nil
	}}
}
func fetchManifest(ctx context.Context, c *http.Client, raw string) (ReleaseManifest, error) {
	var m ReleaseManifest
	if _, e := secureURL(raw); e != nil {
		return m, e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if e != nil {
		return m, e
	}
	res, e := c.Do(req)
	if e != nil {
		return m, errors.New("无法连接更新源。")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return m, fmt.Errorf("更新源 HTTP %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(b) > 65536 {
		return m, errors.New("更新清单读取失败或过大。")
	}
	if e = json.Unmarshal(b, &m); e != nil {
		return m, errors.New("更新清单格式无效。")
	}
	return m, validateManifest(m)
}
func downloadRelease(ctx context.Context, c *http.Client, m ReleaseManifest, dir string) (string, error) {
	if e := validateManifest(m); e != nil {
		return "", e
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return "", e
	}
	req, e := http.NewRequestWithContext(ctx, "GET", m.URL, nil)
	if e != nil {
		return "", e
	}
	res, e := c.Do(req)
	if e != nil {
		return "", errors.New("发行包下载失败。")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Errorf("发行包 HTTP %d", res.StatusCode)
	}
	if res.ContentLength >= 0 && res.ContentLength != m.Size {
		return "", errors.New("安装包大小与清单不符。")
	}
	f, e := os.CreateTemp(dir, "cloudmount-*.part")
	if e != nil {
		return "", e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	h := sha256.New()
	n, e := io.Copy(io.MultiWriter(f, h), io.LimitReader(res.Body, m.Size+1))
	if e != nil || n != m.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), m.SHA256) {
		return "", errors.New("安装包大小或 SHA-256 校验失败；未保留。")
	}
	if e = f.Sync(); e != nil {
		return "", e
	}
	if e = f.Close(); e != nil {
		return "", e
	}
	filename := filepath.Join(dir, "CloudMount-v"+strings.TrimPrefix(m.Version, "v")+"-verified-"+m.SHA256[:12]+".zip")
	if e = os.Rename(f.Name(), filename); e != nil {
		return "", e
	}
	return filename, nil
}

func filterRestores(in []Profile) []Profile {
	out := []Profile{}
	seen := map[string]bool{}
	for _, p := range in {
		if !p.ReadOnly || len(out) >= 20 {
			continue
		}
		v, e := validateProfile(p, []string{p.Remote})
		if e != nil || seen[v.Drive] {
			continue
		}
		seen[v.Drive] = true
		out = append(out, v)
	}
	return out
}
func (s Settings) restores() []Profile {
	p := append([]Profile(nil), s.AutoMounts...)
	if s.AutoMount != nil {
		p = append(p, *s.AutoMount)
	}
	return filterRestores(p)
}
