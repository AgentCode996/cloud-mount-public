package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type TransferRequest struct {
	Remote, Path, Local      string
	Upload                   bool
	TargetRemote, TargetPath string
	Move                     bool
	Directory                bool
	Resume                   bool
	Backup                   *BackupPlan
}
type TransferJob struct {
	ID           int
	Request      TransferRequest
	State, Error string
	Summary      string
	Bytes, Total int64
	Speed        float64
	Attempts     int
}
type TransferQueue struct {
	mu           sync.Mutex
	jobs         []TransferJob
	next         int
	running      bool
	engine       *Engine
	historyPath  string
	historyError string
	activeID     int
	cancel       context.CancelFunc
}

func NewTransferQueue(e *Engine) *TransferQueue { return &TransferQueue{engine: e} }
func (q *TransferQueue) Snapshot() []TransferJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	return append([]TransferJob(nil), q.jobs...)
}
func (q *TransferQueue) Busy() bool { q.mu.Lock(); defer q.mu.Unlock(); return q.running }
func (q *TransferQueue) Enqueue(req TransferRequest) (int, error) {
	if err := validateTransfer(req); err != nil {
		return 0, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if req.Backup != nil {
		for _, j := range q.jobs {
			if j.Request.Backup != nil && j.Request.Backup.ID == req.Backup.ID && (j.State == "等待" || j.State == "执行中") {
				return 0, errors.New("此备份计划已有任务")
			}
		}
	}
	if req.Resume {
		return 0, errors.New("只有已失败/中断的目录任务可以手动恢复。")
	}
	if len(q.jobs) >= 100 {
		return 0, errors.New("任务历史最多 100 项，请等待队列空闲后清理已完成任务。")
	}
	q.next++
	q.jobs = append(q.jobs, TransferJob{ID: q.next, Request: req, State: "等待", Total: -1})
	if err := q.persist(); err != nil {
		q.jobs = q.jobs[:len(q.jobs)-1]
		q.next--
		return 0, err
	}
	q.start()
	return q.next, nil
}
func (q *TransferQueue) Retry(id int) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.ID == id && (j.State == "失败" || j.State == "中断") {
			old := *j
			if j.Request.Directory {
				j.Request.Resume = true
			}
			j.State = "等待"
			j.Error = ""
			j.Bytes = 0
			j.Total = -1
			j.Speed = 0
			if err := q.persist(); err != nil {
				*j = old
				return err
			}
			q.start()
			return nil
		}
	}
	return errors.New("只能重新尝试失败的任务。")
}
func (q *TransferQueue) start() {
	if !q.running {
		q.running = true
		go q.worker()
	}
}
func (q *TransferQueue) worker() {
	for {
		q.mu.Lock()
		idx := -1
		for i := range q.jobs {
			if q.jobs[i].State == "等待" {
				idx = i
				break
			}
		}
		if idx < 0 {
			q.running = false
			q.mu.Unlock()
			return
		}
		j := q.jobs[idx]
		q.jobs[idx].State = "执行中"
		q.jobs[idx].Attempts++
		if err := q.persist(); err != nil {
			q.stopForPersistenceFailure(err)
			q.mu.Unlock()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
		q.activeID = j.ID
		q.cancel = cancel
		q.mu.Unlock()
		work := q.engine.transferFile
		if j.Request.Directory {
			work = q.engine.transferDirectory
		}
		progress := func(b, t int64, s float64) {
			q.mu.Lock()
			q.jobs[idx].Bytes = b
			q.jobs[idx].Total = t
			q.jobs[idx].Speed = s
			q.mu.Unlock()
		}
		var err error
		var summary string
		if j.Request.Backup != nil {
			summary, err = q.engine.runBackup(ctx, *j.Request.Backup, progress)
		} else {
			err = work(ctx, j.Request, progress)
		}
		canceled := ctx.Err() != nil
		cancel()
		q.mu.Lock()
		q.activeID = 0
		q.cancel = nil
		q.jobs[idx].Summary = summary
		if canceled {
			q.jobs[idx].State = "中断"
			q.jobs[idx].Error = "已取消或超时；可能存在部分目标，核对后手动重试。"
		} else if err != nil {
			q.jobs[idx].State = "失败"
			q.jobs[idx].Error = err.Error()
		} else {
			q.jobs[idx].State = "完成"
			if q.jobs[idx].Total >= 0 {
				q.jobs[idx].Bytes = q.jobs[idx].Total
			}
		}
		q.jobs[idx].Speed = 0
		if err := q.persist(); err != nil {
			q.jobs[idx].State = "中断"
			q.jobs[idx].Error = "任务实际结果需手工核对；历史保存失败。"
			q.stopForPersistenceFailure(err)
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}
func (q *TransferQueue) Cancel(id int) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.ID != id {
			continue
		}
		if j.State == "等待" {
			old := *j
			j.State = "中断"
			j.Error = "已取消排队任务"
			if err := q.persist(); err != nil {
				*j = old
				return err
			}
			return nil
		}
		if j.State == "执行中" && q.activeID == id && q.cancel != nil {
			q.cancel()
			return nil
		}
	}
	return errors.New("只能取消等待中或执行中的任务")
}
func validateTransfer(r TransferRequest) error {
	if r.Backup != nil {
		return validateBackup(*r.Backup)
	}
	if r.Directory && r.Move {
		return errors.New("目录任务不支持移动或删除源目录。")
	}
	if r.Move && r.TargetRemote == "" {
		return errors.New("移动必须指定同云盘目标。")
	}
	if !validName(r.Remote) {
		return errors.New("请选择已配置云盘。")
	}
	p, e := normalizeRemotePath(r.Path)
	if e != nil || p == "" || p != r.Path {
		return errors.New("请选择安全的云端文件相对路径。")
	}
	if r.TargetRemote != "" {
		if r.Move && r.TargetRemote != r.Remote {
			return errors.New("移动/重命名只支持同一授权云盘；跨云请先复制并验证。")
		}
		p, e := normalizeRemotePath(r.TargetPath)
		if !validName(r.TargetRemote) || p == "" || p != r.TargetPath || e != nil || r.Upload || r.Remote == r.TargetRemote && r.Path == r.TargetPath {
			return errors.New("请选择不同的目标云盘文件路径。")
		}
		return nil
	}
	if !filepath.IsAbs(r.Local) || strings.ContainsAny(r.Local, "\x00\r\n") {
		return errors.New("请选择本地绝对文件路径。")
	}
	return nil
}
func (e *Engine) knownRemote(ctx context.Context, name string) error {
	r, err := e.Remotes(ctx)
	if err != nil {
		return err
	}
	for _, n := range r {
		if n == name {
			return nil
		}
	}
	return errors.New("云盘配置不存在。")
}
func (e *Engine) remoteStat(ctx context.Context, name, path string) (*CloudEntry, error) {
	if err := e.knownRemote(ctx, name); err != nil {
		return nil, err
	}
	if err := e.Start(ctx); err != nil {
		return nil, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var out struct {
		Item *CloudEntry `json:"item"`
	}
	err := e.rc.Call(ctx, "operations/stat", map[string]any{"fs": name + ":", "remote": path}, &out)
	return out.Item, err
}
func (e *Engine) mutationAllowed(name string) error {
	for _, p := range e.Profiles() {
		if p.Remote == name && !p.ReadOnly {
			return errors.New("此账号存在可写挂载。为避免缓存竞争，请先安全卸载可写盘符。")
		}
	}
	return nil
}
func (e *Engine) transferFile(ctx context.Context, r TransferRequest, progress func(int64, int64, float64)) error {
	if err := validateTransfer(r); err != nil {
		return err
	}
	remote := r.Remote + ":" + r.Path
	src, dst := remote, r.Local
	total := int64(-1)
	if r.TargetRemote != "" {
		if err := e.mutationAllowed(r.TargetRemote); err != nil {
			return err
		}
		if err := e.mutationAllowed(r.Remote); err != nil {
			return err
		}
		source, err := e.remoteStat(ctx, r.Remote, r.Path)
		if err != nil || source == nil || source.IsDir || source.Size < 0 {
			return errors.New("源文件不存在或无法确认大小。")
		}
		total = source.Size
		existing, err := e.remoteStat(ctx, r.TargetRemote, r.TargetPath)
		if err != nil || existing != nil {
			return errors.New("目标已存在或无法确认，不覆盖。")
		}
		src, dst = remote, r.TargetRemote+":"+r.TargetPath
	} else if r.Upload {
		if err := e.mutationAllowed(r.Remote); err != nil {
			return err
		}
		st, err := os.Lstat(r.Local)
		if err != nil || !st.Mode().IsRegular() {
			return errors.New("本地源文件不存在或不是普通文件。")
		}
		total = st.Size()
		existing, err := e.remoteStat(ctx, r.Remote, r.Path)
		if err != nil {
			return errors.New("无法确认目标是否存在，拒绝上传。")
		}
		if existing != nil {
			return errors.New("目标已经存在，不覆盖。请选择另一文件名。")
		}
		src, dst = r.Local, remote
	} else {
		entry, err := e.remoteStat(ctx, r.Remote, r.Path)
		if err != nil || entry == nil || entry.IsDir {
			return errors.New("云端文件不存在或无法确认。")
		}
		total = entry.Size
		if total < 0 {
			return errors.New("云端文件大小未知，无法可靠完成下载。")
		}
		if _, err = os.Lstat(r.Local); !os.IsNotExist(err) {
			return errors.New("本地目标已存在或无法确认，不覆盖。")
		}
		st, err := os.Stat(filepath.Dir(r.Local))
		if err != nil || !st.IsDir() {
			return errors.New("目标目录不存在。")
		}
		f, err := os.CreateTemp(filepath.Dir(r.Local), ".cloudmount-download-*.part")
		if err != nil {
			return errors.New("无法创建下载临时文件。")
		}
		dst = f.Name()
		f.Close()
		defer os.Remove(dst)
	}
	var sourceHash string
	if !r.Move {
		var hashErr error
		if r.Upload {
			sourceHash, hashErr = localBackupHash(r.Local, total)
		} else {
			sourceHash, hashErr = e.remoteBackupHash(ctx, r.Remote, r.Path, total)
		}
		if hashErr != nil {
			return hashErr
		}
	}
	progress(0, total, 0)
	cmdName := "copyto"
	if r.Move {
		cmdName = "moveto"
	}
	args := []string{cmdName, src, dst, "--config", e.Config, "--immutable", "--stats", "1s", "--stats-log-level", "NOTICE", "--use-json-log"}
	if r.Move {
		args = append(args, "--ignore-existing")
	}
	if !r.Upload && r.TargetRemote == "" {
		args[4] = e.Config // temp file is reserved but empty; allow copy into our own generated path only.
		args = append(args[:5], args[6:]...)
	}
	cmd := exec.CommandContext(ctx, e.Binary, e.transferArgs(args)...)
	configureChild(cmd, false)
	cmd.Env = safeEnv(nil)
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return errors.New("无法创建传输进程。")
	}
	cmd.Stdout = io.Discard
	if err = cmd.Start(); err != nil {
		return errors.New("无法启动传输进程。")
	}
	scan := bufio.NewScanner(pipe)
	scan.Buffer(make([]byte, 4096), 1<<20)
	limited := false
	for scan.Scan() {
		if indicatesThrottle(string(scan.Bytes())) {
			limited = true
		}
		var x struct {
			Stats *struct {
				Bytes int64   `json:"bytes"`
				Total int64   `json:"totalBytes"`
				Speed float64 `json:"speed"`
			} `json:"stats"`
		}
		if json.Unmarshal(scan.Bytes(), &x) == nil && x.Stats != nil {
			t := total
			if x.Stats.Total > 0 {
				t = x.Stats.Total
			}
			progress(x.Stats.Bytes, t, x.Stats.Speed)
		}
	}
	if err = cmd.Wait(); err != nil {
		if limited {
			return errors.New(rateLimitedMessage)
		}
		return errors.New("传输未确认完成；请检查账号、网络、权限或目标冲突。可手动重试。")
	}
	if r.TargetRemote != "" {
		st, err := e.remoteStat(ctx, r.TargetRemote, r.TargetPath)
		if err != nil || st == nil || st.IsDir || st.Size != total {
			return errors.New("复制/移动后目标大小无法核实，请检查源及目标，不自动重试。")
		}
		if !r.Move {
			got, err := e.remoteBackupHash(ctx, r.TargetRemote, r.TargetPath, total)
			if err != nil || got != sourceHash {
				return errors.New("跨云复制后 SHA-256 无法确认一致，保留源文件，核对目标。")
			}
		}
		if r.Move {
			original, err := e.remoteStat(ctx, r.Remote, r.Path)
			if err != nil || original != nil {
				return errors.New("移动结果未确认：源文件仍在或无法核实，请刷新核对。")
			}
		}
	} else if r.Upload {
		st, err := e.remoteStat(ctx, r.Remote, r.Path)
		if err != nil || st == nil || st.IsDir || st.Size != total {
			return errors.New("上传后目标大小无法核实，请刷新目录，不自动重试。")
		}
		got, err := e.remoteBackupHash(ctx, r.Remote, r.Path, total)
		if err != nil || got != sourceHash {
			return errors.New("上传后 SHA-256 未确认一致，保留源文件并核对目标。")
		}
	} else {
		st, err := os.Stat(dst)
		if err != nil || st.Size() != total {
			return errors.New("下载文件大小校验未通过。")
		}
		got, err := localBackupHash(dst, total)
		if err != nil || got != sourceHash {
			return errors.New("下载后 SHA-256 校验失败，未提交目标。")
		}
		if err = os.Link(dst, r.Local); err != nil {
			return errors.New("无法无覆盖地提交下载（目标已存在或文件系统不支持硬链接）。")
		}
	}
	progress(total, total, 0)
	return nil
}
func safeChildPath(base, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.TrimSpace(name) != name || strings.ContainsAny(name, "/\\\x00\r\n") || strings.Contains(name, ":") {
		return "", errors.New("请输入单个安全文件/目录名称。")
	}
	if base == "" {
		return name, nil
	}
	p, err := normalizeRemotePath(base)
	if err != nil || p != base {
		return "", errors.New("非法目录。")
	}
	return base + "/" + name, nil
}
func (e *Engine) CreateFolder(ctx context.Context, remote, base, name string) error {
	path, err := safeChildPath(base, name)
	if err != nil {
		return err
	}
	if err = e.mutationAllowed(remote); err != nil {
		return err
	}
	item, err := e.remoteStat(ctx, remote, path)
	if err != nil || item != nil {
		return errors.New("目标已存在或无法确认，不创建。")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err = e.rc.Call(ctx, "operations/mkdir", map[string]any{"fs": remote + ":", "remote": path}, nil); err != nil {
		return errors.New("创建文件夹未确认。")
	}
	return nil
}
func (e *Engine) DeleteFile(ctx context.Context, remote, path string, expectedSize int64) error {
	p, err := normalizeRemotePath(path)
	if err != nil || p == "" || p != path {
		return errors.New("请选择有效文件。")
	}
	if err = e.mutationAllowed(remote); err != nil {
		return err
	}
	item, err := e.remoteStat(ctx, remote, path)
	if err != nil || item == nil || item.IsDir || item.Size != expectedSize {
		return errors.New("所选文件已变化、不是普通文件或无法核实，拒绝删除。")
	}
	e.mu.Lock()
	err = e.rc.Call(ctx, "operations/deletefile", map[string]any{"fs": remote + ":", "remote": path}, nil)
	e.mu.Unlock()
	if err != nil {
		return safeTransferError(err, "文件删除未确认，请刷新目录。")
	}
	remaining, err := e.remoteStat(ctx, remote, path)
	if err != nil || remaining != nil {
		return errors.New("远端删除后仍存在或无法核对；不报告成功，不自动重试。")
	}
	return nil
}
