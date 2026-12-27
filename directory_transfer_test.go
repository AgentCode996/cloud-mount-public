package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPersistentInterruptedQueue(t *testing.T) {
	d := t.TempDir()
	p := filepath.Join(d, "tasks.json")
	r := TransferRequest{Remote: "demo", Path: "file", Local: filepath.Join(d, "source"), Upload: true}
	jobs := []TransferJob{{ID: 8, Request: r, State: "执行中", Attempts: 1}, {ID: 9, Request: r, State: "等待"}, {ID: 10, Request: r, State: "完成"}}
	b, _ := json.Marshal(jobs)
	if e := os.WriteFile(p, b, 0600); e != nil {
		t.Fatal(e)
	}
	q := NewPersistentTransferQueue(NewEngine("", "", ""), p)
	got := q.Snapshot()
	if len(got) != 3 || got[0].State != "中断" || got[1].State != "中断" || got[2].State != "完成" || q.Busy() {
		t.Fatal(got)
	}
	q = NewPersistentTransferQueue(NewEngine("", "", ""), p)
	if q.Snapshot()[0].State != "中断" {
		t.Fatal("not persisted")
	}
}
func TestLiveDirectoryTransfer(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified local rclone required")
	}
	d := t.TempDir()
	davRoot := filepath.Join(d, "dav")
	s3Root := filepath.Join(d, "s3")
	local := filepath.Join(d, "local")
	for _, p := range []string{davRoot, filepath.Join(s3Root, "test-bucket"), filepath.Join(local, "child"), filepath.Join(local, "empty")} {
		if err := os.MkdirAll(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(local, "child", "one.txt"), []byte("directory fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	dav := startFixtureServer(t, bin, davRoot, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	s3 := startFixtureServer(t, bin, s3Root, "s3", "--auth-key", "fixture-access,fixture-secret")
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 120*time.Second)
	defer c()
	defer e.Close(ctx)
	if err := e.ConfigureDAV(ctx, DAVOpenList, "dav", dav, "fixture", "test-only", false); err != nil {
		t.Fatal(err)
	}
	if err := e.ConfigureStorage(ctx, StorageConfig{Kind: "s3", Name: "s3", Endpoint: s3, User: "fixture-access", Secret: "fixture-secret"}); err != nil {
		t.Fatal(err)
	}
	p := func(int64, int64, float64) {}
	r := TransferRequest{Remote: "dav", Path: "folder", Local: local, Upload: true, Directory: true}
	if err := e.transferDirectory(ctx, r, p); err != nil {
		t.Fatal("directory upload", err)
	}
	if err := e.transferDirectory(ctx, r, p); err == nil {
		t.Fatal("existing dir overwritten")
	}
	r.Resume = true
	if err := e.transferDirectory(ctx, r, p); err != nil {
		t.Fatal("immutable resume", err)
	}
	if err := e.transferDirectory(ctx, TransferRequest{Remote: "dav", Path: "folder", TargetRemote: "s3", TargetPath: "test-bucket/copied", Directory: true}, p); err != nil {
		t.Fatal("cross directory copy", err)
	}
	dst := filepath.Join(d, "download")
	if err := e.transferDirectory(ctx, TransferRequest{Remote: "s3", Path: "test-bucket/copied", Local: dst, Directory: true}, p); err != nil {
		t.Fatal("directory download", err)
	}
	b, err := os.ReadFile(filepath.Join(dst, "child", "one.txt"))
	if err != nil || string(b) != "directory fixture" {
		t.Fatal("bad content", err)
	}
	if _, err = os.Stat(filepath.Join(davRoot, "folder", "child", "one.txt")); err != nil {
		t.Fatal("source removed")
	}
	t.Log("Actual network directory upload / immutable retry / cross-WebDAV-S3 copy / download, content checked, source retained")
}
