package main

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type CloudEntry struct {
	Name  string
	IsDir bool
	Size  int64
}

// ListEntries only reads the current directory of a previously configured remote.
// It never downloads, modifies or recursively traverses cloud contents.
func (e *Engine) ListEntries(ctx context.Context, name, rawPath string) ([]CloudEntry, error) {
	if !validName(name) {
		return nil, errors.New("请选择已配置云盘。")
	}
	path, err := normalizeRemotePath(rawPath)
	if err != nil {
		return nil, err
	}
	remotes, err := e.Remotes(ctx)
	if err != nil {
		return nil, err
	}
	known := false
	for _, n := range remotes {
		if n == name {
			known = true
			break
		}
	}
	if !known {
		return nil, errors.New("所选云盘配置不存在。")
	}
	if err = e.Start(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var result struct {
		List []CloudEntry `json:"list"`
	}
	if err = e.rc.Call(ctx, "operations/list", map[string]any{"fs": name + ":", "remote": path, "opt": map[string]any{"recurse": false, "noMimeType": true, "noModTime": true}}, &result); err != nil {
		return nil, errors.New("目录读取未确认。请检查授权或网络；未下载或修改文件。")
	}
	if len(result.List) > 1000 {
		return nil, errors.New("本目录超过 1000 项，请直接输入更具体的相对目录。")
	}
	seen := map[string]bool{}
	entries := make([]CloudEntry, 0, len(result.List))
	for _, x := range result.List {
		if x.Name == "" || x.Name == "." || x.Name == ".." || strings.ContainsAny(x.Name, "/\\\x00\r\n") {
			return nil, errors.New("目录返回无法安全解析的名称。")
		}
		if !seen[x.Name] {
			entries = append(entries, x)
			seen[x.Name] = true
		}
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}

type TransferSnapshot struct {
	Bytes     int64        `json:"bytes"`
	Speed     float64      `json:"speed"`
	Transfers int64        `json:"transfers"`
	Errors    int64        `json:"errors"`
	Mounts    []MountQueue `json:"-"`
}
type MountQueue struct {
	Drive                      string
	ReadOnly, Known            bool
	Pending, Uploading, Errors int
	BytesUsed                  int64
	OutOfSpace                 bool
	MetadataUnsafe             bool
}

// StatusSnapshot reads counters from the authenticated local engine only. It
// does not start a remote or change jobs. Unknown cache data stays unknown.
func (e *Engine) StatusSnapshot(ctx context.Context) (TransferSnapshot, error) {
	var s TransferSnapshot
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.rc == nil {
		return s, errors.New("挂载引擎尚未运行。没有可读取的传输统计。")
	}
	if err := e.rc.Call(ctx, "core/stats", map[string]any{"short": true}, &s); err != nil {
		return s, errors.New("暂无法读取引擎传输统计。")
	}
	for _, p := range e.active {
		q := MountQueue{Drive: p.Drive, ReadOnly: p.ReadOnly}
		if p.ReadOnly {
			q.Known = true
		} else {
			var v struct {
				DiskCache *struct {
					UploadsQueued     int    `json:"uploadsQueued"`
					UploadsInProgress int    `json:"uploadsInProgress"`
					ErroredFiles      int    `json:"erroredFiles"`
					BytesUsed         int64  `json:"bytesUsed"`
					OutOfSpace        bool   `json:"outOfSpace"`
					PathMeta          string `json:"pathMeta"`
				} `json:"diskCache"`
			}
			if e.rc.Call(ctx, "vfs/stats", map[string]any{"fs": p.Remote + ":" + p.Path}, &v) == nil && v.DiskCache != nil {
				q.Known = true
				q.Pending = v.DiskCache.UploadsQueued
				q.Uploading = v.DiskCache.UploadsInProgress
				q.Errors = v.DiskCache.ErroredFiles
				q.BytesUsed = v.DiskCache.BytesUsed
				q.OutOfSpace = v.DiskCache.OutOfSpace
				q.MetadataUnsafe = checkDirtyVFSMetadata(ctx, e.Cache, v.DiskCache.PathMeta) != nil
			}
		}
		s.Mounts = append(s.Mounts, q)
	}
	sort.Slice(s.Mounts, func(i, j int) bool { return s.Mounts[i].Drive < s.Mounts[j].Drive })
	return s, nil
}
func sizeText(n int64) string {
	if n < 0 {
		return "未知"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	v := float64(n)
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
