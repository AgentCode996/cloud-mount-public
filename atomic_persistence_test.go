package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHistoryRepeatedRecoveryRetryCancel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tasks.json")
	p := BackupPlan{ID: "repeat-plan", SourceLocal: dir, TargetRemote: "target", TargetPath: "backup", IntervalHours: 24}
	req := TransferRequest{Backup: &p}
	if e := atomicWriteJSON(path, "tasks", []TransferJob{{ID: 1, Request: req, State: "执行中", Attempts: 1}}); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 25; i++ {
		q := NewPersistentTransferQueue(NewEngine("", "", ""), path)
		if e := q.HistoryError(); e != "" {
			t.Fatalf("recovery iteration %d: %s", i, e)
		}
		if jobs := q.Snapshot(); len(jobs) != 1 || jobs[0].State != "中断" {
			t.Fatal("interrupted recovery missing")
		}
		// Keep the test queue isolated and prevent any worker or external IO.
		q.running = true
		if e := q.Retry(1); e != nil {
			t.Fatal("retry persistence failed", e)
		}
		if e := q.Cancel(1); e != nil {
			t.Fatal("cancel persistence failed", e)
		}
	}
	q := NewPersistentTransferQueue(NewEngine("", "", ""), path)
	if e := q.HistoryError(); e != "" || len(q.Snapshot()) != 1 || q.Snapshot()[0].State != "中断" {
		t.Fatal("final recovery", e)
	}
	t.Log("25 repeated disk recovery, retry and cancel cycles; each read handle closed before replacement")
}
func TestAtomicJSONFailurePreservesOld(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "prefs.json")
	if e := atomicWriteJSON(path, "prefs", map[string]string{"original": "keep"}); e != nil {
		t.Fatal(e)
	}
	old, _ := os.ReadFile(path)
	if e := atomicWriteJSON(path, "prefs", make(chan int)); e == nil {
		t.Fatal("invalid encoding silently accepted")
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(old, got) {
		t.Fatal("old JSON changed on encoding failure")
	}
	blocked := filepath.Join(d, "blocked.json")
	if e := os.Mkdir(blocked, 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := filepath.Join(blocked, "sentinel")
	if e := os.WriteFile(sentinel, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := atomicWriteJSON(blocked, "prefs", map[string]string{"new": "value"}); e == nil {
		t.Fatal("directory target replaced")
	}
	if b, e := os.ReadFile(sentinel); e != nil || string(b) != "keep" {
		t.Fatal("old destination removed", e)
	}
	entries, _ := filepath.Glob(filepath.Join(d, "prefs-*.tmp"))
	if len(entries) != 0 {
		t.Fatal("temporary staging files leaked")
	}
}
func TestHistoryFailedWriteStopsQueue(t *testing.T) {
	d := t.TempDir()
	history := filepath.Join(d, "tasks.json")
	if e := os.Mkdir(history, 0700); e != nil {
		t.Fatal(e)
	}
	sentinel := filepath.Join(history, "sentinel")
	os.WriteFile(sentinel, []byte("keep"), 0600)
	p := BackupPlan{ID: "fail-plan", SourceLocal: d, TargetRemote: "target", TargetPath: "backup", IntervalHours: 24}
	q := NewTransferQueue(nil)
	q.historyPath = history
	q.jobs = []TransferJob{{ID: 1, Request: TransferRequest{Backup: &p}, State: "等待"}, {ID: 2, Request: TransferRequest{Backup: &p}, State: "等待"}}
	// A nil engine would panic if the worker ran despite a failed history commit.
	q.start()
	deadline := time.Now().Add(3 * time.Second)
	for q.Busy() {
		if time.Now().After(deadline) {
			t.Fatal("queue did not stop")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if q.HistoryError() == "" {
		t.Fatal("failure hidden")
	}
	for _, j := range q.Snapshot() {
		if j.State != "中断" {
			t.Fatal("pending job continued despite failed history write")
		}
	}
	if b, e := os.ReadFile(sentinel); e != nil || string(b) != "keep" {
		t.Fatal("old history target altered", e)
	}
	if _, e := q.Enqueue(TransferRequest{Backup: &p}); e == nil {
		t.Fatal("queue resumed before recovery")
	}
}
func TestCorruptHistoryNoRewrite(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "tasks.json")
	raw := []byte("[] trailing-invalid-data")
	os.WriteFile(p, raw, 0600)
	q := NewPersistentTransferQueue(NewEngine("", "", ""), p)
	if q.HistoryError() == "" {
		t.Fatal("corrupt trailing bytes accepted")
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, raw) {
		t.Fatal("corrupt history overwritten")
	}
	// Valid completed history is not needlessly rewritten on load.
	valid := []TransferJob{}
	b, _ := json.Marshal(valid)
	os.WriteFile(p, b, 0600)
	if q = NewPersistentTransferQueue(NewEngine("", "", ""), p); q.HistoryError() != "" {
		t.Fatal(q.HistoryError())
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, b) {
		t.Fatal("unchanged history rewritten")
	}
}

func TestCorruptSettingsNoRewrite(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "preferences.json")
	raw := []byte("{broken config")
	if e := os.WriteFile(p, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := loadSettings(p); e == nil {
		t.Fatal("corrupt settings accepted")
	}
	if e := saveSettings(p, Settings{}); e == nil {
		t.Fatal("corrupt settings overwritten")
	}
	if b, _ := os.ReadFile(p); !bytes.Equal(raw, b) {
		t.Fatal("original configuration changed")
	}
}
