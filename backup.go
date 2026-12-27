package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type BackupPlan struct {
	ID            string    `json:"id"`
	SourceLocal   string    `json:"source_local,omitempty"`
	SourceRemote  string    `json:"source_remote,omitempty"`
	SourcePath    string    `json:"source_path,omitempty"`
	TargetRemote  string    `json:"target_remote"`
	TargetPath    string    `json:"target_path"`
	IntervalHours int       `json:"interval_hours"`
	Enabled       bool      `json:"enabled"`
	Next          time.Time `json:"next"`
}

func validateBackup(p BackupPlan) error {
	if !validName(p.ID) || !validName(p.TargetRemote) {
		return errors.New("请选择有效的备份计划和目标账号。")
	}
	if v, e := normalizeRemotePath(p.TargetPath); e != nil || v == "" || v != p.TargetPath || strings.Contains(v, ".cloudmount-versions") {
		return errors.New("备份目标须是明确安全的非根目录。")
	}
	if (p.SourceLocal == "") == (p.SourceRemote == "") {
		return errors.New("选择本地或云端源目录之一。")
	}
	if p.SourceLocal != "" {
		if !filepath.IsAbs(p.SourceLocal) || strings.ContainsAny(p.SourceLocal, "\x00\r\n") {
			return errors.New("请选择本地绝对目录。")
		}
	} else {
		if !validName(p.SourceRemote) {
			return errors.New("请选择源云盘。")
		}
		if v, e := normalizeRemotePath(p.SourcePath); e != nil || v != p.SourcePath {
			return errors.New("非法云端源目录。")
		}
		if p.SourceRemote == p.TargetRemote && (p.SourcePath == "" || p.SourcePath == p.TargetPath || strings.HasPrefix(p.TargetPath, p.SourcePath+"/") || strings.HasPrefix(p.SourcePath, p.TargetPath+"/")) {
			return errors.New("同一云盘源和目标不得相同或互相包含。")
		}
	}
	if p.IntervalHours != 1 && p.IntervalHours != 6 && p.IntervalHours != 24 && p.IntervalHours != 168 {
		return errors.New("备份间隔只允许 1、6、24 或168小时。")
	}
	return nil
}

type backupFile struct {
	Path    string
	Size    int64
	ModTime time.Time
}

func (e *Engine) backupSourceList(ctx context.Context, p BackupPlan) ([]backupFile, error) {
	files := []backupFile{}
	if p.SourceLocal != "" {
		st, er := os.Lstat(p.SourceLocal)
		if er != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("本地备份源不是普通目录")
		}
		er = filepath.WalkDir(p.SourceLocal, func(path string, d fs.DirEntry, er error) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if er != nil {
				return er
			}
			if d.Type()&os.ModeSymlink != 0 {
				return errors.New("不跟随符号链接或重解析路径")
			}
			if d.IsDir() {
				return nil
			}
			if !d.Type().IsRegular() {
				return errors.New("不支持特殊文件")
			}
			rel, er := filepath.Rel(p.SourceLocal, path)
			if er != nil {
				return er
			}
			inf, er := d.Info()
			if er != nil {
				return er
			}
			files = append(files, backupFile{filepath.ToSlash(rel), inf.Size(), inf.ModTime()})
			if len(files) > 10000 {
				return errors.New("单次备份最多10000个文件，请拆分计划")
			}
			return nil
		})
		if er != nil {
			return nil, errors.New("本地目录读取不完整或含不安全文件；未开始备份")
		}
	} else {
		if er := e.knownRemote(ctx, p.SourceRemote); er != nil {
			return nil, er
		}
		cmd := exec.CommandContext(ctx, e.Binary, e.transferArgs([]string{"lsjson", p.SourceRemote + ":" + p.SourcePath, "--recursive", "--files-only", "--no-mimetype", "--config", e.Config})...)
		configureChild(cmd, false)
		cmd.Env = safeEnv(nil)
		sink := &throttleSink{}
		cmd.Stderr = sink
		pipe, er := cmd.StdoutPipe()
		if er != nil {
			return nil, errors.New("无法读取云端目录")
		}
		if er = cmd.Start(); er != nil {
			return nil, errors.New("无法启动源目录读取")
		}
		b, er := io.ReadAll(io.LimitReader(pipe, 8<<20+1))
		if er != nil || len(b) > 8<<20 {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, errors.New("云端目录太大，请拆分备份计划")
		}
		if er = cmd.Wait(); er != nil || json.Unmarshal(b, &files) != nil || len(files) > 10000 {
			if sink.limited {
				return nil, errors.New(rateLimitedMessage)
			}
			return nil, errors.New("云端源目录读取不完整或过大")
		}
	}
	seen := map[string]bool{}
	for _, f := range files {
		v, er := normalizeRemotePath(f.Path)
		k := strings.ToLower(v)
		if er != nil || v == "" || v != f.Path || seen[k] || f.Size < 0 || strings.HasPrefix(v, ".cloudmount-versions/") {
			return nil, errors.New("源目录含无法安全备份的路径、重复名称或未知大小")
		}
		seen[k] = true
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, nil
}
func hashReader(r io.Reader, size int64) (string, error) {
	if size < 0 {
		return "", errors.New("文件大小未知")
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(r, size+1))
	if e != nil || n != size {
		return "", errors.New("文件内容或长度发生变化")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func localBackupHash(path string, size int64) (string, error) {
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() != size {
		return "", errors.New("源文件已变化")
	}
	f, e := os.Open(path)
	if e != nil {
		return "", errors.New("源文件无法读取")
	}
	defer f.Close()
	opened, e := f.Stat()
	if e != nil || !os.SameFile(st, opened) {
		return "", errors.New("源文件在打开时变化")
	}
	sum, err := hashReader(f, size)
	after, e := f.Stat()
	if err != nil || e != nil || after.Size() != st.Size() || !after.ModTime().Equal(st.ModTime()) {
		return "", errors.New("源文件在校验期间变化")
	}
	return sum, nil
}
func (e *Engine) remoteBackupHash(ctx context.Context, remote, path string, size int64) (string, error) {
	item, er := e.remoteStat(ctx, remote, path)
	if er != nil || item == nil || item.IsDir || item.Size != size {
		return "", safeTransferError(er, "云端校验前文件大小不一致")
	}
	// Official rclone RC operation returns a native hash if supported. Only
	// SHA-256 of the actual file qualifies; fall back to streamed content
	// hashed by the same globally limited rclone process.
	e.mu.Lock()
	defer e.mu.Unlock()
	var info struct{ Hashes []string }
	if er = e.rc.Call(ctx, "operations/fsinfo", map[string]any{"fs": remote + ":"}, &info); er != nil {
		return "", safeTransferError(er, "无法检查远端内容校验能力")
	}
	native := false
	for _, h := range info.Hashes {
		if strings.EqualFold(strings.ReplaceAll(h, "-", ""), "sha256") {
			native = true
		}
	}
	var out struct{ Hash string }
	if native {
		er = e.rc.Call(ctx, "operations/hashsumfile", map[string]any{"fs": remote + ":", "remote": path, "hashType": "sha256", "download": false}, &out)
		if er != nil && safeTransferError(er, "unknown").Error() == rateLimitedMessage {
			return "", errors.New(rateLimitedMessage)
		}
		if er == nil && validSHA256(out.Hash) {
			return strings.ToLower(out.Hash), nil
		}
		// If a supported native hash is temporarily unavailable, do not
		// treat a missing digest as equality. A full content read is safe.
	}
	out.Hash = ""
	if er = e.rc.Call(ctx, "operations/hashsumfile", map[string]any{"fs": remote + ":", "remote": path, "hashType": "sha256", "download": true}, &out); er != nil || !validSHA256(out.Hash) {
		return "", safeTransferError(er, "云端内容校验未完成；不会仅凭大小判定相同")
	}
	return strings.ToLower(out.Hash), nil
}
func validSHA256(s string) bool { b, e := hex.DecodeString(s); return e == nil && len(b) == 32 }
func joinCloud(base, rel string) string {
	if base == "" {
		return rel
	}
	return base + "/" + rel
}

// Append-only backup: compare actual content SHA-256; equal bytes skip, conflicts
// go into a deterministic versioned path. Never call sync, delete, move, or
// disable immutable. Multiple different remote aliases pointing to the same
// root cannot be safely detected; UI must explicitly scope the target.
func (e *Engine) runBackup(ctx context.Context, p BackupPlan, progress func(int64, int64, float64)) (string, error) {
	if er := validateBackup(p); er != nil {
		return "", er
	}
	if er := e.knownRemote(ctx, p.TargetRemote); er != nil {
		return "", er
	}
	if er := e.mutationAllowed(p.TargetRemote); er != nil {
		return "", er
	}
	if p.SourceLocal != "" {
		for _, mounted := range e.Profiles() {
			if strings.EqualFold(filepath.VolumeName(p.SourceLocal), mounted.Drive) {
				return "", errors.New("请直接选择授权云盘作为源，不要使用本工具映射的盘符进行备份。")
			}
		}
	}
	if p.SourceRemote != "" {
		if er := e.mutationAllowed(p.SourceRemote); er != nil {
			return "", er
		}
	}
	files, er := e.backupSourceList(ctx, p)
	if er != nil {
		return "", er
	}
	var total, done int64
	for _, f := range files {
		if f.Size > 1<<62-total {
			return "", errors.New("备份大小超出上限")
		}
		total += f.Size
	}
	uploaded, skipped, versions, reused := 0, 0, 0, 0
	// Only reuse bytes previously verified inside this backup's authorized
	// destination scope. Never enumerate or search a user's whole cloud.
	verifiedDest := map[string]string{}
	if err := e.Start(ctx); err != nil {
		return "", err
	}
	e.mu.Lock()
	var capabilities struct{ Features struct{ Copy bool } }
	capErr := e.rc.Call(ctx, "operations/fsinfo", map[string]any{"fs": p.TargetRemote + ":"}, &capabilities)
	e.mu.Unlock()
	if capErr != nil && safeTransferError(capErr, "unknown").Error() == rateLimitedMessage {
		return "", errors.New(rateLimitedMessage)
	}

	summary := func() string {
		return fmt.Sprintf("新增 %d · 相同跳过 %d · 新版本 %d · 同账号复用尝试 %d（不覆盖、不删除）", uploaded, skipped, versions, reused)
	}
	progress(0, total, 0)
	for _, f := range files {
		if ctx.Err() != nil {
			return summary(), ctx.Err()
		}
		src := p.SourceLocal
		var hash string
		if p.SourceLocal != "" {
			src = filepath.Join(p.SourceLocal, filepath.FromSlash(f.Path))
			hash, er = localBackupHash(src, f.Size)
		} else {
			srcPath := joinCloud(p.SourcePath, f.Path)
			src = p.SourceRemote + ":" + srcPath
			hash, er = e.remoteBackupHash(ctx, p.SourceRemote, srcPath, f.Size)
		}
		if er != nil {
			return summary(), er
		}
		target := joinCloud(p.TargetPath, f.Path)
		existing, er := e.remoteStat(ctx, p.TargetRemote, target)
		if er != nil {
			return summary(), safeTransferError(er, "无法确认目标文件，已停止备份")
		}
		versioned := false
		if existing != nil {
			if existing.IsDir {
				return summary(), errors.New("目标同名目录冲突，未修改")
			}
			if existing.Size == f.Size {
				got, er := e.remoteBackupHash(ctx, p.TargetRemote, target, f.Size)
				if er != nil {
					return summary(), er
				}
				if got == hash {
					verifiedDest[hash] = target
					skipped++
					done += f.Size
					progress(done, total, 0)
					continue
				}
			}
			target = joinCloud(p.TargetPath, ".cloudmount-versions/"+hash+"/"+f.Path)
			versioned = true
			existing, er = e.remoteStat(ctx, p.TargetRemote, target)
			if er != nil {
				return summary(), safeTransferError(er, "无法确认版本目标")
			}
			if existing != nil {
				if existing.IsDir || existing.Size != f.Size {
					return summary(), errors.New("版本路径冲突，未覆盖")
				}
				got, er := e.remoteBackupHash(ctx, p.TargetRemote, target, f.Size)
				if er != nil || got != hash {
					return summary(), errors.New("已存在版本内容不一致，未覆盖")
				}
				verifiedDest[hash] = target
				skipped++
				done += f.Size
				progress(done, total, 0)
				continue
			}
		}
		originalSrc := src
		reuse := false
		if previous, ok := verifiedDest[hash]; ok && previous != target && capabilities.Features.Copy {
			// Reconfirm the same-scope candidate before asking rclone to use
			// its official backend server-side copy (may fall back to streaming).
			if h, err := e.remoteBackupHash(ctx, p.TargetRemote, previous, f.Size); err == nil && h == hash {
				src = p.TargetRemote + ":" + previous
				reuse = true
			} else if err != nil && safeTransferError(err, "unknown").Error() == rateLimitedMessage {
				return summary(), errors.New(rateLimitedMessage)
			}
		}
		args := []string{"copyto", src, p.TargetRemote + ":" + target, "--config", e.Config, "--immutable", "--checksum", "--stats", "1s", "--stats-log-level", "NOTICE", "--use-json-log"}
		transferProgress := func(b, t int64, s float64) { progress(done+b, total, s) }
		er = e.runTransferCommand(ctx, args, transferProgress)
		if er != nil && reuse && safeTransferError(er, "unknown").Error() != rateLimitedMessage && ctx.Err() == nil {
			// An unsupported server-side operation may fail. Never overwrite
			// partial/new targets: only ordinary-transfer fallback if absence
			// is confirmed, or accept an already-verified complete target.
			item, statErr := e.remoteStat(ctx, p.TargetRemote, target)
			if statErr == nil && item == nil {
				args[1] = originalSrc
				reuse = false
				er = e.runTransferCommand(ctx, args, transferProgress)
			} else if statErr == nil && item != nil && !item.IsDir && item.Size == f.Size {
				if h, hashErr := e.remoteBackupHash(ctx, p.TargetRemote, target, f.Size); hashErr == nil && h == hash {
					er = nil
				}
			}
		}
		if er != nil {
			return summary(), safeTransferError(er, "备份传输未确认，已有文件保留，核对后手动重试")
		}
		item, er := e.remoteStat(ctx, p.TargetRemote, target)
		if er != nil || item == nil || item.IsDir || item.Size != f.Size {
			return summary(), errors.New("备份后大小无法核对，未确认完成")
		}
		got, er := e.remoteBackupHash(ctx, p.TargetRemote, target, f.Size)
		if er != nil || got != hash {
			return summary(), errors.New("备份后 SHA-256 不一致，源可能变化；未删除或覆盖任何原文件")
		}
		verifiedDest[hash] = target
		if reuse {
			reused++
		}
		if versioned {
			versions++
		} else {
			uploaded++
		}
		done += f.Size
		progress(done, total, 0)
	}
	return summary(), nil
}

// A configured recurring plan only runs while app is open; missed intervals
// coalesce into one run and failures/interrupted runs require explicit recovery.
func dueBackup(p BackupPlan, now time.Time, jobs []TransferJob) bool {
	if !p.Enabled || p.Next.IsZero() || now.Before(p.Next) || validateBackup(p) != nil {
		return false
	}
	for i := len(jobs) - 1; i >= 0; i-- {
		j := jobs[i]
		if j.Request.Backup != nil && j.Request.Backup.ID == p.ID {
			return j.State == "完成"
		}
	}
	return true
}
