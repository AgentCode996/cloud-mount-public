package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLiveTransferQueue(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified local rclone binary required")
	}
	root := t.TempDir()
	cloud := filepath.Join(root, "cloud")
	if e := os.Mkdir(cloud, 0700); e != nil {
		t.Fatal(e)
	}
	cloud2 := filepath.Join(root, "cloud2")
	if e := os.Mkdir(cloud2, 0700); e != nil {
		t.Fatal(e)
	}
	cfg := filepath.Join(root, "rclone.conf")
	if e := os.WriteFile(cfg, []byte("[demo]\ntype = alias\nremote = "+cloud+"\n[other]\ntype = alias\nremote = "+cloud2+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	engine := NewEngine(bin, cfg, filepath.Join(root, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 120*time.Second)
	defer c()
	defer engine.Close(ctx)
	q := NewTransferQueue(engine)
	src := filepath.Join(root, "original.txt")
	if e := os.WriteFile(src, []byte("synthetic content"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := engine.CreateFolder(ctx, "demo", "", "folder"); e != nil {
		t.Fatal("create folder", e)
	}
	wait := func(id int, want string) {
		t.Helper()
		for i := 0; i < 300; i++ {
			for _, j := range q.Snapshot() {
				if j.ID == id && (j.State == "完成" || j.State == "失败") {
					if j.State != want {
						t.Fatalf("task %d state %s: %s", id, j.State, j.Error)
					}
					return
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatal("queue timeout")
	}
	add := func(r TransferRequest) int {
		t.Helper()
		id, e := q.Enqueue(r)
		if e != nil {
			t.Fatal(e)
		}
		return id
	}
	r := TransferRequest{Remote: "demo", Path: "folder/new.txt", Local: src, Upload: true}
	wait(add(r), "完成")
	if b, e := os.ReadFile(filepath.Join(cloud, "folder", "new.txt")); e != nil || string(b) != "synthetic content" {
		t.Fatal("upload content", e)
	}
	if e := os.WriteFile(src, []byte("different"), 0600); e != nil {
		t.Fatal(e)
	}
	id := add(r)
	wait(id, "失败")
	if e := q.Retry(id); e != nil {
		t.Fatal(e)
	}
	wait(id, "失败")
	dst := filepath.Join(root, "download.txt")
	wait(add(TransferRequest{Remote: "demo", Path: "folder/new.txt", Local: dst}), "完成")
	if b, e := os.ReadFile(dst); e != nil || string(b) != "synthetic content" {
		t.Fatal("download content", e)
	}
	wait(add(TransferRequest{Remote: "demo", Path: "folder/new.txt", Local: dst}), "失败")
	cross := TransferRequest{Remote: "demo", Path: "folder/new.txt", TargetRemote: "other", TargetPath: "copied.txt"}
	wait(add(cross), "完成")
	wait(add(cross), "失败")
	if b, e := os.ReadFile(filepath.Join(cloud2, "copied.txt")); e != nil || string(b) != "synthetic content" {
		t.Fatal("cross copy content", e)
	}
	if _, e := os.Stat(filepath.Join(cloud, "folder", "new.txt")); e != nil {
		t.Fatal("cross copy removed source")
	}

	move := TransferRequest{Remote: "other", Path: "copied.txt", TargetRemote: "other", TargetPath: "renamed.txt", Move: true}
	wait(add(move), "完成")
	if _, e := os.Stat(filepath.Join(cloud2, "copied.txt")); !os.IsNotExist(e) {
		t.Fatal("move original remains")
	}
	if b, e := os.ReadFile(filepath.Join(cloud2, "renamed.txt")); e != nil || string(b) != "synthetic content" {
		t.Fatal("rename mismatch")
	}

	if e := engine.DeleteFile(ctx, "demo", "folder/new.txt", 999); e == nil {
		t.Fatal("changed size deleted")
	}
	if e := engine.DeleteFile(ctx, "demo", "folder/new.txt", 17); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(filepath.Join(cloud, "folder", "new.txt")); !os.IsNotExist(e) {
		t.Fatal("delete not confirmed")
	}
	t.Log("Actual rclone upload/download, collision refusal, explicit retry, folder creation and guarded file deletion verified")
}
