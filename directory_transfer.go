package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func (e *Engine) runTransferCommand(ctx context.Context, args []string, progress func(int64, int64, float64)) error {
	cmd := exec.CommandContext(ctx, e.Binary, e.transferArgs(args)...)
	configureChild(cmd, false)
	cmd.Env = safeEnv(nil)
	p, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	cmd.Stdout = io.Discard
	if err = cmd.Start(); err != nil {
		return err
	}
	scan := bufio.NewScanner(p)
	scan.Buffer(make([]byte, 4096), 1<<20)
	limited := false
	for scan.Scan() {
		if indicatesThrottle(string(scan.Bytes())) {
			limited = true
		}
		var v struct {
			Stats *struct {
				Bytes, TotalBytes int64
				Speed             float64
			} `json:"stats"`
		}
		if json.Unmarshal(scan.Bytes(), &v) == nil && v.Stats != nil {
			progress(v.Stats.Bytes, v.Stats.TotalBytes, v.Stats.Speed)
		}
	}
	err = cmd.Wait()
	if err != nil && limited {
		return errors.New(rateLimitedMessage)
	}
	return err
}
func (e *Engine) transferDirectory(ctx context.Context, r TransferRequest, progress func(int64, int64, float64)) error {
	if err := validateTransfer(r); err != nil {
		return err
	}
	if !r.Directory || r.Move {
		return errors.New("无效目录传输请求。")
	}
	src, dst := r.Remote+":"+r.Path, r.Local
	var targetRemote, targetPath string
	download := !r.Upload && r.TargetRemote == ""
	stage := ""
	if r.Upload {
		if err := e.mutationAllowed(r.Remote); err != nil {
			return err
		}
		st, err := os.Lstat(r.Local)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return errors.New("请选择普通本地目录。")
		}
		if err = filepath.WalkDir(r.Local, func(_ string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				return errors.New("源目录内存在符号链接，拒绝跟随。")
			}
			return nil
		}); err != nil {
			return err
		}
		src, dst = r.Local, r.Remote+":"+r.Path
		targetRemote, targetPath = r.Remote, r.Path
	} else {
		entry, err := e.remoteStat(ctx, r.Remote, r.Path)
		if err != nil || entry == nil || !entry.IsDir {
			return errors.New("源云目录不存在或无法核实。")
		}
		if r.TargetRemote != "" {
			if err = e.mutationAllowed(r.Remote); err != nil {
				return err
			}
			if err = e.mutationAllowed(r.TargetRemote); err != nil {
				return err
			}
			if r.Remote == r.TargetRemote && (r.TargetPath == r.Path || strings.HasPrefix(r.TargetPath, r.Path+"/") || strings.HasPrefix(r.Path, r.TargetPath+"/")) {
				return errors.New("禁止复制到相互包含的目录。")
			}
			dst = r.TargetRemote + ":" + r.TargetPath
			targetRemote, targetPath = r.TargetRemote, r.TargetPath
		} else {
			if _, err = os.Lstat(r.Local); !os.IsNotExist(err) {
				return errors.New("本地目标目录已存在，不覆盖。请选择新目录。")
			}
			stage, err = os.MkdirTemp(filepath.Dir(r.Local), ".cloudmount-folder-")
			if err != nil {
				return errors.New("无法创建独立下载临时目录。")
			}
			dst = stage
			defer os.RemoveAll(stage)
		}
	}
	if targetRemote != "" {
		existing, err := e.remoteStat(ctx, targetRemote, targetPath)
		if err != nil {
			return errors.New("无法确认目标目录状态。")
		}
		if existing != nil && !existing.IsDir {
			return errors.New("目标存在同名文件，拒绝复制。")
		}
		if existing != nil && !r.Resume {
			return errors.New("目录目标已存在，初次复制不覆盖。")
		}
	}
	progress(0, -1, 0)
	args := []string{"copy", src, dst, "--config", e.Config, "--immutable", "--create-empty-src-dirs", "--stats", "1s", "--stats-log-level", "NOTICE", "--use-json-log"}
	if err := e.runTransferCommand(ctx, args, progress); err != nil {
		return safeTransferError(err, "目录复制未确认完成，可能已有部分文件。不会删源或覆盖已有不同文件；核对后可手动重试。")
	}
	if err := e.runTransferCommand(ctx, []string{"check", src, dst, "--one-way", "--download", "--config", e.Config, "--use-json-log"}, func(int64, int64, float64) {}); err != nil {
		return errors.New("目录内容核验失败；未自动删除或覆盖。")
	}
	if download {
		if err := commitDirectory(stage, r.Local); err != nil {
			return err
		}
	}
	return nil
}

// Claim a new destination directory exclusively. Link each validated staged file
// to a new name; this never overwrites, including concurrent external writers.
func commitDirectory(stage, dst string) error {
	if err := os.Mkdir(dst, 0700); err != nil {
		return errors.New("目标目录已存在或无法创建；未覆盖。")
	}
	err := filepath.WalkDir(stage, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == stage {
			return nil
		}
		rel, err := filepath.Rel(stage, p)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
			return errors.New("不安全目录路径")
		}
		target := filepath.Join(dst, rel)
		if d.Type()&os.ModeSymlink != 0 {
			return errors.New("不安全符号链接")
		}
		if d.IsDir() {
			return os.Mkdir(target, 0700)
		}
		if !d.Type().IsRegular() {
			return errors.New("不是普通文件")
		}
		return os.Link(p, target)
	})
	if err != nil {
		return errors.New("目录提交未全部完成，可能留下此任务新建的部分目录。现有文件未覆盖，请人工核对。")
	}
	return nil
}
