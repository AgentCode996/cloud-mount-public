package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const OpenListVersion = "v4.2.10"
const OpenListBundledName = "openlist-v4.2.10-windows-amd64.zip"
const OpenListReleaseURL = "https://github.com/OpenListTeam/OpenList/releases/download/v4.2.10/openlist-windows-amd64.zip"
const OpenListArchiveSHA = "e5317fb186a541558421ffebd4b0b9579d0292f9e884025f0b85994bbf6c7c81"
const OpenListWindowsSHA = "23578aabc8e04770fc75b705e7ad50f7391b03f6ec7f68957fa89b7b03b3761d"
const OpenListLinuxSHA = "439853bb90f427c217789451f3d28cbcdf2192f11717fb00144ae7dc61bfb79f"
const openListArchiveSize int64 = 59999218
const openListExeSize int64 = 171722752

func openListHTTPClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || r.URL.Scheme != "https" || r.URL.User != nil {
			return errors.New("拒绝不安全重定向")
		}
		switch r.URL.Hostname() {
		case "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
		return errors.New("拒绝非官方发布域名")
	}}
}
func DownloadOpenList(ctx context.Context, dest string, progress func(int64, int64)) error {
	if runtime.GOOS != "windows" {
		return errors.New("此组件下载仅用于 Windows x64")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dest), "openlist-download-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	req, err := http.NewRequestWithContext(ctx, "GET", OpenListReleaseURL, nil)
	if err != nil {
		return err
	}
	res, err := openListHTTPClient().Do(req)
	if err != nil {
		return errors.New("官方 OpenList 下载失败")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength >= 0 && res.ContentLength != openListArchiveSize {
		return errors.New("官方发行包长度或状态不符")
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h, &progressCounter{fn: progress, total: openListArchiveSize}), io.LimitReader(res.Body, openListArchiveSize+1))
	if err != nil || n != openListArchiveSize || fmt.Sprintf("%x", h.Sum(nil)) != OpenListArchiveSHA {
		return errors.New("OpenList 下载校验失败，未执行")
	}
	if err = f.Close(); err != nil {
		return err
	}
	return InstallOpenListArchive(f.Name(), dest)
}

type progressCounter struct {
	n, total int64
	fn       func(int64, int64)
}

func (p *progressCounter) Write(b []byte) (int, error) {
	p.n += int64(len(b))
	if p.fn != nil {
		p.fn(p.n, p.total)
	}
	return len(b), nil
}
func InstallOpenListArchive(archive, dest string) error {
	if !matchesSHA256(archive, OpenListArchiveSHA) {
		return errors.New("仅接受固定官方 OpenList v4.2.10 Windows x64 发行 ZIP，SHA256 校验失败")
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	if len(z.File) != 1 || z.File[0].Name != "openlist.exe" || !z.File[0].Mode().IsRegular() || z.File[0].UncompressedSize64 != uint64(openListExeSize) {
		return errors.New("官方组件归档结构异常")
	}
	if matchesSHA256(dest, OpenListWindowsSHA) {
		return nil
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("已有不同组件，不覆盖，请先检查")
	}
	if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(dest), "openlist-extract-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	r, err := z.File[0].Open()
	if err != nil {
		return err
	}
	defer r.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(r, openListExeSize+1))
	if err != nil || n != openListExeSize || fmt.Sprintf("%x", h.Sum(nil)) != OpenListWindowsSHA {
		return errors.New("解包后组件校验失败")
	}
	if err = f.Close(); err != nil {
		return err
	}
	if _, err = os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("目标已经存在，未覆盖")
	}
	// Claim a new file without replacing even if another process races us.
	if err := os.Link(f.Name(), dest); err == nil {
		return nil
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return errors.New("无法安全独占目标文件，未覆盖")
	}
	from, err := os.Open(f.Name())
	if err != nil {
		out.Close()
		os.Remove(dest)
		return err
	}
	_, err = io.Copy(out, from)
	from.Close()
	ce := out.Close()
	if err != nil || ce != nil || !matchesSHA256(dest, OpenListWindowsSHA) {
		os.Remove(dest)
		return errors.New("组件提交校验失败")
	}
	return nil
}

type OpenListManager struct {
	mu             sync.Mutex
	Root, Binary   string
	BundledArchive string
	Port           int
	cmd            *exec.Cmd
	done           chan struct{}
}

func NewOpenListManager(root string) *OpenListManager {
	return &OpenListManager{Root: root, Binary: filepath.Join(root, "bin", "openlist.exe"), Port: 5244}
}
func (m *OpenListManager) hasBundled() bool {
	if m.BundledArchive == "" {
		return false
	}
	f, e := os.Lstat(m.BundledArchive)
	return e == nil && f.Mode().IsRegular()
}
func (m *OpenListManager) PrepareBundled() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.verified() {
		return nil
	}
	if !m.hasBundled() {
		return errors.New("未找到内置官方 OpenList 发行包")
	}
	if m.cmd != nil {
		select {
		case <-m.done:
		default:
			return errors.New("独立 OpenList 正运行，未更改组件")
		}
	}
	return InstallOpenListArchive(m.BundledArchive, m.Binary)
}
func (m *OpenListManager) verified() bool {
	if runtime.GOOS == "windows" {
		return matchesSHA256(m.Binary, OpenListWindowsSHA)
	}
	return matchesSHA256(m.Binary, OpenListLinuxSHA)
}
func (m *OpenListManager) URL() string        { return fmt.Sprintf("http://127.0.0.1:%d", m.Port) }
func (m *OpenListManager) configPath() string { return filepath.Join(m.Root, "data", "config.json") }
func (m *OpenListManager) needsInitialPassword() bool {
	_, e := os.Stat(filepath.Join(m.Root, "data", "data.db"))
	return os.IsNotExist(e)
}
func (m *OpenListManager) configure() error {
	data := filepath.Join(m.Root, "data")
	if err := os.MkdirAll(data, 0700); err != nil {
		return err
	}
	p := m.configPath()
	var cfg map[string]any
	if b, e := os.ReadFile(p); e == nil {
		if len(b) > 1<<20 || json.Unmarshal(b, &cfg) != nil {
			return errors.New("独立 OpenList 配置损坏，不启动")
		}
		sc, ok := cfg["scheme"].(map[string]any)
		if !ok || sc["address"] != "127.0.0.1" || sc["http_port"] != float64(m.Port) || sc["https_port"] != float64(-1) || cfg["force"] != true {
			return errors.New("独立 OpenList 配置并非安全回环绑定，拒绝启动")
		}
		for _, key := range []string{"s3", "ftp", "sftp", "mcp"} {
			if x, ok := cfg[key].(map[string]any); ok && x["enable"] == true {
				return errors.New("检测到额外监听服务，拒绝启动")
			}
		}
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	cfg = map[string]any{"force": true, "site_url": m.URL(), "scheme": map[string]any{"address": "127.0.0.1", "http_port": m.Port, "https_port": -1, "force_https": false, "unix_file": ""}, "database": map[string]any{"type": "sqlite3", "db_file": filepath.Join(data, "data.db"), "table_prefix": "x_"}, "temp_dir": filepath.Join(data, "temp"), "bleve_dir": filepath.Join(data, "bleve"), "log": map[string]any{"enable": false}, "tls_insecure_skip_verify": false, "s3": map[string]any{"enable": false}, "ftp": map[string]any{"enable": false}, "sftp": map[string]any{"enable": false}, "mcp": map[string]any{"enable": false}, "cors": map[string]any{"allow_origins": []string{m.URL()}, "allow_methods": []string{"GET", "POST", "OPTIONS", "PROPFIND"}, "allow_headers": []string{"*"}}}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(b)
	return err
}
func (m *OpenListManager) Running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd == nil {
		return false
	}
	select {
	case <-m.done:
		return false
	default:
		return true
	}
}
func (m *OpenListManager) Start(ctx context.Context, password string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd != nil {
		select {
		case <-m.done:
			m.cmd = nil
		default:
			return nil
		}
	}
	if !m.verified() {
		return errors.New("未找到校验通过的官方 OpenList 独立组件")
	}
	if m.needsInitialPassword() && (len(password) < 12 || strings.ContainsAny(password, "\x00\r\n")) {
		return errors.New("首次启动需要至少12字符的本机管理密码")
	}
	if err := m.configure(); err != nil {
		return err
	}
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", m.Port))
	if err != nil {
		return errors.New("本机 OpenList 端口已占用，未停止其他服务")
	}
	l.Close()
	cmd := exec.Command(m.Binary, "server", "--data", filepath.Join(m.Root, "data"), "--config", m.configPath())
	cmd.Dir = m.Root
	configureChild(cmd, false)
	env := []string{}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "OPENLIST_") {
			env = append(env, v)
		}
	}
	if password != "" {
		env = append(env, "OPENLIST_ADMIN_PASSWORD="+password)
	}
	cmd.Env = env
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		return errors.New("OpenList 独立服务启动失败")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	m.cmd, m.done = cmd, done
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("拒绝本机服务重定向") }}
	for i := 0; i < 100; i++ {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return errors.New("服务启动已取消")
		case <-done:
			return errors.New("OpenList 进程已退出，请核对组件配置")
		default:
		}
		r, err := client.Get(m.URL() + "/ping")
		if err == nil {
			r.Body.Close()
			if r.StatusCode == 200 {
				return nil
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	return errors.New("OpenList 未在本机回环地址就绪")
}
func (m *OpenListManager) Stop(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cmd == nil {
		return nil
	}
	select {
	case <-m.done:
		m.cmd = nil
		return nil
	default:
	}
	if runtime.GOOS != "windows" {
		_ = m.cmd.Process.Signal(os.Interrupt)
	} else {
		_ = m.cmd.Process.Kill()
	}
	select {
	case <-m.done:
		m.cmd = nil
		return nil
	case <-ctx.Done():
		return errors.New("独立服务尚未停止，请稍后重试")
	}
}
