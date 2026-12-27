package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

func localCanonical(p string) string {
	// rclone uses Windows extended paths for long cache paths. Normalize only
	// local drive paths; network UNC caches are not our app-owned local cache.
	if strings.HasPrefix(p, `\\?\`) && !strings.HasPrefix(strings.ToLower(p), `\\?\unc\`) {
		p = strings.TrimPrefix(p, `\\?\`)
	}
	return filepath.Clean(p)
}
func scopedMetaPath(cacheRoot, reported string) (string, error) {
	root := localCanonical(filepath.Join(cacheRoot, "vfsMeta"))
	p := localCanonical(reported)
	if cacheRoot == "" || reported == "" || !filepath.IsAbs(root) || !filepath.IsAbs(p) {
		return "", errors.New("写缓存元数据位置无法安全核实，未卸载")
	}
	root, e := filepath.EvalSymlinks(root)
	if e != nil {
		return "", errors.New("写缓存元数据根目录不可读，未卸载")
	}
	p, e = filepath.EvalSymlinks(p)
	if e != nil {
		return "", errors.New("写缓存元数据目录不可读，未卸载")
	}
	rel, e := filepath.Rel(root, p)
	if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", errors.New("写缓存元数据位置超出应用缓存范围，未卸载")
	}
	return p, nil
}

// rclone synchronous writeback can fail while its async queue counters remain
// zero. Its pinned official cache metadata persists Dirty until successful
// store. Inspect only Dirty in the exact authenticated mount's cache scope;
// never read or print file contents/names, never delete or modify metadata.
func checkDirtyVFSMetadata(ctx context.Context, cacheRoot, reported string) error {
	p, e := scopedMetaPath(cacheRoot, reported)
	if e != nil {
		return e
	}
	n := 0
	return filepath.WalkDir(p, func(_path string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return errors.New("写缓存核实超时，未卸载")
		}
		if walkErr != nil {
			return errors.New("写缓存元数据读取未确认，未卸载")
		}
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("写缓存含不安全链接，未卸载")
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("写缓存含无法核实的元数据，未卸载")
		}
		n++
		if n > 100000 {
			return errors.New("写缓存元数据数量超出本次核实上限，未卸载")
		}
		b, e := readBoundedFile(_path, 2<<20)
		if e != nil {
			return errors.New("写缓存元数据读取未确认，未卸载")
		}
		var m struct{ Dirty *bool }
		if json.Unmarshal(b, &m) != nil || m.Dirty == nil {
			return errors.New("写缓存元数据不完整，未卸载")
		}
		if *m.Dirty {
			return errors.New("写缓存存在未同步数据，已拒绝卸载。请保持盘符和缓存、恢复网络并核对文件写入。")
		}
		return nil
	})
}
