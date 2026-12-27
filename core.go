package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const Version = "2.5.3"
const Product = "CloudMount 云盘挂载"

type Profile struct {
	Remote   string
	Path     string
	Drive    string
	Network  bool
	ReadOnly bool
	CacheGiB int
}

func validateProfile(p Profile, remotes []string) (Profile, error) {
	p.Remote = strings.TrimSuffix(strings.TrimSpace(p.Remote), ":")
	if !validName(p.Remote) {
		return p, errors.New("请选择已配置的云盘。")
	}
	known := false
	for _, r := range remotes {
		if strings.TrimSuffix(r, ":") == p.Remote {
			known = true
		}
	}
	if !known {
		return p, errors.New("云盘未配置，请先通过 rclone 配置。")
	}
	path, err := normalizeRemotePath(p.Path)
	if err != nil {
		return p, err
	}
	p.Path = path
	p.Drive = strings.ToUpper(strings.TrimSpace(p.Drive))
	if len(p.Drive) == 1 {
		p.Drive += ":"
	}
	if len(p.Drive) != 2 || p.Drive[0] < 'D' || p.Drive[0] > 'Z' || p.Drive[1] != ':' {
		return p, errors.New("请选择 D: 到 Z: 的有效盘符。")
	}
	if p.CacheGiB < 1 || p.CacheGiB > 100 {
		p.CacheGiB = 5
	}
	return p, nil
}
func validName(s string) bool {
	if len(s) == 0 || len(s) > 120 || strings.HasPrefix(s, "-") || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._- ", r)) {
			return false
		}
	}
	return true
}
func mountParams(p Profile) map[string]any {
	cacheMode := "off"
	if !p.ReadOnly {
		cacheMode = "writes"
	}
	return map[string]any{"fs": p.Remote + ":" + p.Path, "mountPoint": p.Drive,
		"mountOpt": map[string]any{"NetworkMode": p.Network},
		"vfsOpt":   map[string]any{"ReadOnly": p.ReadOnly, "CacheMode": cacheMode, "CacheMaxSize": fmt.Sprintf("%dG", p.CacheGiB), "WriteBack": "0s"}}
}
func parseRemotes(b []byte) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, s := range strings.Split(string(b), "\n") {
		s = strings.TrimSpace(s)
		if !strings.HasSuffix(s, ":") {
			continue
		}
		s = strings.TrimSuffix(s, ":")
		if validName(s) && !seen[s] {
			result = append(result, s)
			seen[s] = true
		}
	}
	sort.Strings(result)
	return result
}
func safeEnv(extra map[string]string) []string {
	env := []string{}
	for _, s := range os.Environ() {
		key := strings.ToUpper(strings.SplitN(s, "=", 2)[0])
		if strings.HasPrefix(key, "RCLONE_RC_") {
			continue
		}
		if _, ok := extra[key]; !ok {
			env = append(env, s)
		}
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

type RC interface {
	Call(context.Context, string, map[string]any, any) error
}
type client struct {
	endpoint string
	user     string
	password string
	http     *http.Client
}

func (c *client) Call(ctx context.Context, method string, p map[string]any, out any) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/"+method, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(c.user, c.password)
	res, err := c.http.Do(req)
	if err != nil {
		return errors.New("本地挂载引擎没有响应。")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		// Never propagate raw RC errors: they may include tokens, URLs or names.
		// Only OAuth-specific consumers can use a pre-classified diagnostic.
		var detail struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&detail)
		return &rcFailure{status: res.StatusCode, category: oauthDiagnostic("连接检查", detail.Error, "服务商连接失败")}
	}
	if out == nil {
		_, err = io.Copy(io.Discard, res.Body)
		return err
	}
	return json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out)
}

type rcFailure struct {
	status   int
	category error
}

func (e *rcFailure) Error() string {
	return fmt.Sprintf("挂载引擎返回错误（HTTP %d）；请检查云盘登录、目录、盘符或 WinFsp 组件。", e.status)
}

type Engine struct {
	Binary      string
	Config      string
	Cache       string
	Limits      TransferLimits
	mu          sync.Mutex
	process     *exec.Cmd
	rc          *client
	done        chan struct{}
	active      map[string]Profile
	mountPoints map[string]string
	issues      *MountIssues
}

func NewEngine(bin, config, cache string) *Engine {
	return &Engine{Binary: bin, Config: config, Cache: cache, active: map[string]Profile{}, mountPoints: map[string]string{}, issues: newMountIssues(config)}
}
func (e *Engine) EnsureDirs() error {
	if e.Binary == "" {
		return errors.New("未找到已校验的官方 rclone 1.76.1。请按组件说明获取，再重启本工具。")
	}
	for _, p := range []string{filepath.Dir(e.Config), e.Cache} {
		if err := os.MkdirAll(p, 0700); err != nil {
			return err
		}
	}
	return nil
}
func (e *Engine) Remotes(ctx context.Context) ([]string, error) {
	if err := e.EnsureDirs(); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, e.Binary, "listremotes", "--config", e.Config)
	configureChild(cmd, false)
	cmd.Env = safeEnv(nil)
	b, err := cmd.Output()
	if err != nil {
		return nil, errors.New("无法读取云盘列表。请检查配置、引擎版本，若配置已加密需在 rclone 中完成解锁。")
	}
	return parseRemotes(b), nil
}
func randomSecret() (string, error) {
	b := make([]byte, 32)
	_, e := rand.Read(b)
	return hex.EncodeToString(b), e
}
func (e *Engine) Start(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rc != nil {
		select {
		case <-e.done:
			e.rc = nil
			e.process = nil
		default:
			return nil
		}
	}
	if err := e.EnsureDirs(); err != nil {
		return err
	}
	if len(e.active) > 0 {
		return errors.New("上一挂载引擎已停止，但仍有挂载记录。请关闭占用盘符的程序、重启本工具并核对盘符。")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	addr := l.Addr().String()
	l.Close()
	pw, err := randomSecret()
	if err != nil {
		return err
	}
	c := &client{endpoint: "http://" + addr, user: "cloudmount", password: pw, http: &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("禁止本地控制器重定向") }}}
	cmd := exec.Command(e.Binary, append([]string{"rcd", "--config", e.Config, "--cache-dir", e.Cache, "--rc-addr", addr, "--rc-user", "cloudmount", "--log-level", "DEBUG", "--use-json-log"}, e.Limits.args()...)...)
	cmd.Env = safeEnv(map[string]string{"RCLONE_RC_PASS": pw})
	cmd.Stderr = &mountIssueWriter{target: e.issues}
	cmd.Stdout = io.Discard
	configureChild(cmd, false)
	if err := cmd.Start(); err != nil {
		return errors.New("无法启动 rclone 挂载引擎。")
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return ctx.Err()
		case <-done:
			return errors.New("挂载引擎启动失败；可能存在加密配置或 WinFsp 安装问题。")
		case <-timeout.C:
			_ = cmd.Process.Kill()
			return errors.New("等待挂载引擎超时。")
		case <-ticker.C:
			callctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
			var got struct {
				PID int `json:"pid"`
			}
			err := c.Call(callctx, "core/pid", map[string]any{}, &got)
			cancel()
			if err == nil && got.PID == cmd.Process.Pid {
				e.rc = c
				e.done = done
				e.process = cmd
				return nil
			}
		}
	}
}
func (e *Engine) Mount(ctx context.Context, p Profile) error {
	remotes, err := e.Remotes(ctx)
	if err != nil {
		return err
	}
	p, err = validateProfile(p, remotes)
	if err != nil {
		return err
	}
	if occupied(p.Drive) {
		return errors.New("此盘符已被占用，请选择其他盘符。")
	}
	if err = e.Start(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, ok := e.active[p.Drive]; ok {
		return errors.New("此盘符已经由本工具挂载。")
	}
	if !p.ReadOnly {
		if err := e.issues.blocked(); err != nil {
			return err
		}
		for _, a := range e.active {
			if a.Remote == p.Remote && !a.ReadOnly {
				return errors.New("同一云盘已有可写挂载，为保护写缓存请先卸载该盘符。")
			}
		}
	}
	// Windows registers a different implementation than Linux. Let rclone select
	// its documented default instead of hard-coding "mount".
	var types struct {
		MountTypes []string `json:"mountTypes"`
	}
	if err := e.rc.Call(ctx, "mount/types", nil, &types); err != nil || len(types.MountTypes) == 0 {
		return errors.New("rclone 未报告可用的挂载组件，请核对 WinFsp 安装。")
	}
	// Track immediately so that a timed-out request can be reconciled rather than silently abandoned.
	e.active[p.Drive] = p
	e.mountPoints[p.Drive] = p.Drive
	e.issues.setMount(p)
	var out struct {
		MountPoint string `json:"mountPoint"`
	}
	err = e.rc.Call(ctx, "mount/mount", mountParams(p), &out)
	if err != nil {
		// Definitive API errors leave no successful mount; network/timeouts could hide a late success.
		if strings.Contains(err.Error(), "HTTP ") {
			delete(e.active, p.Drive)
			delete(e.mountPoints, p.Drive)
			e.issues.dropMount(p.Drive)
		}
		return err
	}
	if out.MountPoint != "" && normalizedDrive(out.MountPoint) != p.Drive {
		return errors.New("挂载引擎返回了不同盘符，暂不认定成功，请检查状态。")
	}
	if out.MountPoint != "" {
		e.mountPoints[p.Drive] = out.MountPoint
	}
	return nil
}

type VFSStats struct {
	InUse     int `json:"inUse"`
	DiskCache *struct {
		UploadsInProgress int    `json:"uploadsInProgress"`
		UploadsQueued     int    `json:"uploadsQueued"`
		ErroredFiles      int    `json:"erroredFiles"`
		PathMeta          string `json:"pathMeta"`
		OutOfSpace        bool   `json:"outOfSpace"`
	} `json:"diskCache"`
}

func checkSafeUnmount(ctx context.Context, rc RC, p Profile, cacheRoot ...string) error {
	if p.ReadOnly {
		return nil
	}
	var s VFSStats
	if err := rc.Call(ctx, "vfs/stats", map[string]any{"fs": p.Remote + ":" + p.Path}, &s); err != nil {
		return errors.New("无法确认待上传文件状态，没有卸载。请稍后再试。")
	}
	if s.DiskCache == nil {
		return errors.New("无法核实写缓存，请先等待所有写入完成。")
	}
	if s.DiskCache.OutOfSpace {
		return errors.New("写缓存空间不足，已拒绝卸载。请释放空间并确认远端写入。")
	}
	if s.DiskCache.UploadsInProgress > 0 || s.DiskCache.UploadsQueued > 0 || s.DiskCache.ErroredFiles > 0 {
		return fmt.Errorf("写缓存仍有待上传 %d、上传中 %d 或错误 %d 的文件，已拒绝卸载。请等待上传成功。", s.DiskCache.UploadsQueued, s.DiskCache.UploadsInProgress, s.DiskCache.ErroredFiles)
	}
	if len(cacheRoot) > 0 {
		if err := checkDirtyVFSMetadata(ctx, cacheRoot[0], s.DiskCache.PathMeta); err != nil {
			return err
		}
	}
	return nil
}
func (e *Engine) Unmount(ctx context.Context, drive string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	p, ok := e.active[drive]
	if !ok {
		return errors.New("只能卸载本工具创建的盘符。")
	}
	if e.rc == nil {
		return errors.New("挂载引擎不可用，没有强制卸载。")
	}
	if !p.ReadOnly {
		if err := e.issues.blocked(); err != nil {
			return err
		}
	}
	if err := checkSafeUnmount(ctx, e.rc, p, e.Cache); err != nil {
		return err
	}
	if !p.ReadOnly {
		if err := e.issues.blocked(); err != nil {
			return err
		}
	}
	point := e.mountPoints[drive]
	if point == "" {
		point = drive
	}
	if err := e.rc.Call(ctx, "mount/unmount", map[string]any{"mountPoint": point}, nil); err != nil {
		// Timeout may have left a pending record rather than an actual mount. Only
		// clear it if the authenticated engine confirms no such mount and the letter is unoccupied.
		var list struct {
			MountPoints []string `json:"mountPoints"`
		}
		if e.rc.Call(ctx, "mount/listmounts", nil, &list) != nil || occupied(drive) {
			return err
		}
		for _, x := range list.MountPoints {
			if normalizedDrive(x) == drive {
				return err
			}
		}
	}
	delete(e.active, drive)
	delete(e.mountPoints, drive)
	e.issues.dropMount(drive)
	if !p.ReadOnly {
		if err := e.issues.blocked(); err != nil {
			return errors.New("盘符已卸载，但检测到仍需核对的删除异常；记录已保留，请打开挂载异常。")
		}
	}
	return nil
}
func (e *Engine) Profiles() []Profile {
	e.mu.Lock()
	defer e.mu.Unlock()
	p := []Profile{}
	for _, a := range e.active {
		p = append(p, a)
	}
	sort.Slice(p, func(i, j int) bool { return p[i].Drive < p[j].Drive })
	return p
}
func (e *Engine) Close(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.active) > 0 {
		return errors.New("仍有挂载盘符，请先卸载。")
	}
	if e.rc == nil {
		return nil
	}
	select {
	case <-e.done:
		e.rc = nil
		return nil
	default:
	}
	// Quit only after all app-owned mounts were successfully unmounted.
	_ = e.rc.Call(ctx, "core/quit", map[string]any{}, nil)
	select {
	case <-e.done:
		e.rc = nil
		return nil
	case <-ctx.Done():
		return errors.New("挂载引擎尚未退出，请重试。")
	}
}

func normalizedDrive(s string) string {
	return strings.ToUpper(strings.TrimRight(strings.TrimSpace(s), "\\/"))
}

func validateDAV(name, endpoint string) error {
	if !validName(name) {
		return errors.New("请输入有效且唯一的云盘名称。")
	}
	_, err := normalizeDAV(DAVGeneric, endpoint)
	return err
}
func (e *Engine) CreateDAV(ctx context.Context, name, endpoint, user, pass string) error {
	return e.ConfigureDAV(ctx, DAVGeneric, name, endpoint, user, pass, false)
}
func (e *Engine) ConfigureDAV(ctx context.Context, preset DAVPreset, name, endpoint, user, pass string, replace bool) error {
	if !validName(name) {
		return errors.New("请输入有效且唯一的云盘名称。")
	}
	endpoint, err := normalizeDAV(preset, endpoint)
	if err != nil {
		return err
	}
	rs, err := e.Remotes(ctx)
	if err != nil {
		return err
	}
	known := false
	for _, n := range rs {
		if strings.EqualFold(n, name) {
			known = true
			break
		}
	}
	if known && !replace {
		return errors.New("此名称已存在，不会覆盖。")
	}
	if replace && !known {
		return errors.New("该云盘已不存在，请刷新。")
	}
	if err = e.Start(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.active) > 0 {
		return errors.New("先完成当前挂载的安全卸载。")
	}
	method := "config/create"
	params := map[string]any{"name": name, "type": "webdav", "parameters": map[string]string{"url": endpoint, "vendor": "other", "user": user, "pass": pass}, "opt": map[string]any{"obscure": true, "nonInteractive": true, "noOutput": true}}
	if replace {
		method = "config/update"
		delete(params, "type")
	}
	if err = e.rc.Call(ctx, method, params, nil); err != nil {
		return errors.New("WebDAV 配置保存未确认；请刷新核对，不会尝试登录其他服务。")
	}
	return nil
}
func (e *Engine) DeleteRemote(ctx context.Context, name string) error {
	if !validName(name) {
		return errors.New("请选择有效云盘。")
	}
	remotes, err := e.Remotes(ctx)
	if err != nil {
		return err
	}
	found := false
	for _, n := range remotes {
		if n == name {
			found = true
		}
	}
	if !found {
		return errors.New("配置已不存在。")
	}
	if err = e.Start(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.active) > 0 {
		return errors.New("请先安全卸载所有当前挂载。")
	}
	if err = e.rc.Call(ctx, "config/delete", map[string]any{"name": name}, nil); err != nil {
		return errors.New("本地配置删除未确认，请刷新。")
	}
	return nil
}
func (e *Engine) TestSavedRemote(ctx context.Context, name string) error {
	if !validName(name) {
		return errors.New("请选择已配置云盘。")
	}
	rs, err := e.Remotes(ctx)
	if err != nil {
		return err
	}
	found := false
	for _, n := range rs {
		if n == name {
			found = true
		}
	}
	if !found {
		return errors.New("未找到云盘配置。")
	}
	if err = e.Start(ctx); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	// Query root metadata only; decode only IsDir rather than displaying file names.
	var result struct {
		Item *struct {
			IsDir bool `json:"IsDir"`
		} `json:"item"`
	}
	if err = e.rc.Call(ctx, "operations/stat", map[string]any{"fs": name + ":", "remote": ""}, &result); err != nil {
		return err
	}
	if result.Item == nil || !result.Item.IsDir {
		return errors.New("连接未确认，请检查授权、网络或该服务是否支持目录状态查询。")
	}
	return nil
}

const officialEngineSHA256 = "a85e45ea173c71fba29698c784a2af6173a3baafc522e67b409c3de6c4ad80c7"

func matchesSHA256(path, expected string) bool {
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return false
	}
	return fmt.Sprintf("%x", h.Sum(nil)) == strings.ToLower(expected)
}

func normalizeRemotePath(raw string) (string, error) {
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", errors.New("目录路径不得含控制字符。")
	}
	path := strings.Trim(strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/")), "/")
	if path == "" {
		return "", nil
	}
	for _, seg := range strings.Split(path, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("请选择云盘内的相对目录，禁止空段或上级跳转。")
		}
	}
	return path, nil
}
func (e *Engine) BrowseDirs(ctx context.Context, name, rawPath string) ([]string, error) {
	if !validName(name) {
		return nil, errors.New("请选择已配置云盘。")
	}
	path, err := normalizeRemotePath(rawPath)
	if err != nil {
		return nil, err
	}
	rs, err := e.Remotes(ctx)
	if err != nil {
		return nil, err
	}
	found := false
	for _, n := range rs {
		if n == name {
			found = true
		}
	}
	if !found {
		return nil, errors.New("云盘配置不存在。")
	}
	if err = e.Start(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var result struct {
		List []struct {
			Name  string `json:"Name"`
			IsDir bool   `json:"IsDir"`
		} `json:"list"`
	}
	if err = e.rc.Call(ctx, "operations/list", map[string]any{"fs": name + ":", "remote": path, "opt": map[string]any{"dirsOnly": true, "recurse": false, "noMimeType": true, "noModTime": true}}, &result); err != nil {
		return nil, errors.New("目录读取未确认，请检查连接与读取权限。")
	}
	if len(result.List) > 1000 {
		return nil, errors.New("当前目录过大；请在目录栏输入已知相对路径。")
	}
	dirs := []string{}
	seen := map[string]bool{}
	for _, x := range result.List {
		if !x.IsDir {
			continue
		}
		if x.Name == "" || x.Name == "." || x.Name == ".." || strings.ContainsAny(x.Name, "/\\\x00\r\n") {
			return nil, errors.New("目录名称无法安全解析。")
		}
		if !seen[x.Name] {
			dirs = append(dirs, x.Name)
			seen[x.Name] = true
		}
	}
	sort.Strings(dirs)
	return dirs, nil
}
