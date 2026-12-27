//go:build windows

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestWindowsHistorySharingConflict(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "tasks.json")
	p := BackupPlan{ID: "lock-plan", SourceLocal: d, TargetRemote: "target", TargetPath: "backup", IntervalHours: 24}
	req := TransferRequest{Backup: &p}
	if e := atomicWriteJSON(path, "tasks", []TransferJob{{ID: 1, Request: req, State: "等待"}}); e != nil {
		t.Fatal(e)
	}
	old, _ := os.ReadFile(path)
	name, _ := syscall.UTF16PtrFromString(path)
	// Deliberately hold a read handle without FILE_SHARE_DELETE. Real Windows
	// sharing rules, no external process and only a synthetic temporary file.
	lock := func() syscall.Handle {
		h, e := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
		if e != nil {
			t.Fatal(e)
		}
		return h
	}
	h := lock()
	q := NewTransferQueue(NewEngine("", "", ""))
	q.historyPath = path
	q.jobs = []TransferJob{{ID: 1, Request: req, State: "等待"}}
	if e := q.Cancel(1); e == nil {
		syscall.CloseHandle(h)
		t.Fatal("locked replacement reported success")
	}
	if q.Snapshot()[0].State != "等待" {
		syscall.CloseHandle(h)
		t.Fatal("failed transition not rolled back")
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, old) {
		syscall.CloseHandle(h)
		t.Fatal("old history not preserved")
	}
	syscall.CloseHandle(h)
	h = lock()
	done := make(chan struct{})
	go func() { time.Sleep(120 * time.Millisecond); syscall.CloseHandle(h); close(done) }()
	if e := q.Cancel(1); e != nil {
		<-done
		t.Fatal("bounded transient sharing retry failed", e)
	}
	<-done
	q = NewPersistentTransferQueue(NewEngine("", "", ""), path)
	if q.HistoryError() != "" || q.Snapshot()[0].State != "中断" {
		t.Fatal("atomic retry not recoverable", q.HistoryError())
	}
	t.Log("Windows denied replacement while locked; old bytes preserved and in-memory rollback; release within bounded retry succeeded")
}
