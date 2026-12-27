package main

import (
	"encoding/json"
	"errors"
	"os"
)

// Job records contain only local/account paths and status, not passwords or tokens.
// Any interrupted or queued task recovered from disk requires explicit retry.
func NewPersistentTransferQueue(e *Engine, path string) *TransferQueue {
	q := NewTransferQueue(e)
	q.historyPath = path
	data, err := readBoundedFile(path, 2<<20)
	if os.IsNotExist(err) {
		return q
	}
	if err != nil {
		q.historyError = "无法完整读取并关闭任务历史，暂不接受新任务。"
		return q
	}
	var jobs []TransferJob
	if err = json.Unmarshal(data, &jobs); err != nil || len(jobs) > 100 {
		q.historyError = "任务历史损坏，请保持文件备份，暂不接受新任务。"
		return q
	}
	recovered := false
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
			recovered = true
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
	if recovered {
		if err = q.persist(); err != nil {
			q.historyError = err.Error()
		}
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
	if err := atomicWriteJSON(q.historyPath, "tasks", q.jobs); err != nil {
		return errors.New("任务历史保存未确认：" + err.Error())
	}
	return nil
}

// A terminal worker write failure is more dangerous than an explicit enqueue
// failure: the target may have changed while persisted history still says
// running. Stop all work until a fresh, successful recovery.
func (q *TransferQueue) stopForPersistenceFailure(err error) {
	q.historyError = "任务历史保存失败，已暂停队列。请保留原历史，检查权限/占用并重启核对。" + err.Error()
	for i := range q.jobs {
		j := &q.jobs[i]
		if j.State == "等待" || j.State == "执行中" {
			j.State = "中断"
			j.Error = q.historyError
			j.Speed = 0
		}
	}
	q.running = false
}
func (q *TransferQueue) HistoryError() string {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.historyError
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
