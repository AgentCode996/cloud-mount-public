package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

// Job records contain only local/account paths and status, not passwords or tokens.
// Any interrupted or queued task recovered from disk requires explicit retry.
func NewPersistentTransferQueue(e *Engine, path string) *TransferQueue {
	q := NewTransferQueue(e)
	q.historyPath = path
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return q
	}
	if err != nil {
		q.historyError = "无法读取任务历史，暂不接受新任务。"
		return q
	}
	defer f.Close()
	var jobs []TransferJob
	if err = json.NewDecoder(io.LimitReader(f, 2<<20)).Decode(&jobs); err != nil || len(jobs) > 100 {
		q.historyError = "任务历史损坏，请保持文件备份，暂不接受新任务。"
		return q
	}
	seen := map[int]bool{}
	for _, j := range jobs {
		if j.ID < 1 || seen[j.ID] || validateTransfer(j.Request) != nil {
			q.historyError = "任务历史格式异常，暂不接受新任务。"
			return q
		}
		seen[j.ID] = true
		if j.ID > q.next {
			q.next = j.ID
		}
		if j.State == "等待" || j.State == "执行中" {
			j.State = "中断"
			j.Error = "程序此前退出。请核对源和目标后手动重试。"
			j.Speed = 0
		}
		if j.State != "完成" && j.State != "失败" && j.State != "中断" {
			q.historyError = "任务历史状态异常，暂不接受新任务。"
			return q
		}
		q.jobs = append(q.jobs, j)
	}
	if err = q.persist(); err != nil {
		q.historyError = err.Error()
	}
	return q
}
func (q *TransferQueue) persist() error {
	if q.historyError != "" {
		return errors.New(q.historyError)
	}
	if q.historyPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(q.historyPath), 0700); err != nil {
		return errors.New("任务历史目录不可写。")
	}
	f, err := os.CreateTemp(filepath.Dir(q.historyPath), "tasks-*.tmp")
	if err != nil {
		return errors.New("任务历史不可写。")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = json.NewEncoder(f).Encode(q.jobs); err != nil {
		return errors.New("任务历史写入失败。")
	}
	if err = f.Sync(); err != nil {
		return errors.New("任务历史同步失败。")
	}
	if err = f.Close(); err != nil {
		return errors.New("任务历史保存失败。")
	}
	if err = os.Rename(f.Name(), q.historyPath); err != nil {
		return errors.New("无法替换任务历史，此操作未确认。")
	}
	return nil
}

func (q *TransferQueue) ClearCompleted() error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.running {
		return errors.New("先等待队列空闲。")
	}
	old := q.jobs
	next := []TransferJob{}
	for _, j := range old {
		if j.State != "完成" {
			next = append(next, j)
		}
	}
	q.jobs = next
	if err := q.persist(); err != nil {
		q.jobs = old
		return err
	}
	return nil
}
