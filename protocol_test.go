package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func startFixtureServer(t *testing.T, bin, root, kind string, args ...string) string {
	t.Helper()
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := l.Addr().String()
	l.Close()
	a := []string{"serve", kind, root, "--addr", addr, "--config", filepath.Join(t.TempDir(), "empty.conf")}
	a = append(a, args...)
	cmd := exec.Command(bin, a...)
	configureChild(cmd, false)
	cmd.Env = safeEnv(nil)
	if e = cmd.Start(); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	for i := 0; i < 80; i++ {
		s, e := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if e == nil {
			s.Close()
			return "http://" + addr
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("loopback server did not start")
	return ""
}
func TestLiveNetworkProtocols(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified rclone required")
	}
	root := t.TempDir()
	davRoot := filepath.Join(root, "webdav")
	s3Root := filepath.Join(root, "s3")
	for _, p := range []string{davRoot, s3Root, filepath.Join(s3Root, "test-bucket")} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	dav := startFixtureServer(t, bin, davRoot, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	s3 := startFixtureServer(t, bin, s3Root, "s3", "--auth-key", "fixture-access,fixture-secret")
	e := NewEngine(bin, filepath.Join(root, "rclone.conf"), filepath.Join(root, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 120*time.Second)
	defer c()
	defer e.Close(ctx)
	if err := e.ConfigureDAV(ctx, DAVOpenList, "dav", dav, "fixture", "test-only", false); err != nil {
		t.Fatal("DAV configure", err)
	}
	if err := e.ConfigureStorage(ctx, StorageConfig{Kind: "s3", Name: "s3", Endpoint: s3, User: "fixture-access", Secret: "fixture-secret", Region: "us-east-1"}); err != nil {
		t.Fatal("S3 configure", err)
	}
	if err := e.TestSavedRemote(ctx, "dav"); err != nil {
		t.Fatal("DAV stat", err)
	}
	if err := e.CreateFolder(ctx, "dav", "", "work"); err != nil {
		t.Fatal("DAV mkdir", err)
	}
	source := filepath.Join(root, "test.txt")
	if err := os.WriteFile(source, []byte("network fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	progress := func(int64, int64, float64) {}
	if err := e.transferFile(ctx, TransferRequest{Remote: "dav", Path: "work/file.txt", Local: source, Upload: true}, progress); err != nil {
		t.Fatal("DAV upload", err)
	}
	if err := e.transferFile(ctx, TransferRequest{Remote: "dav", Path: "work/file.txt", TargetRemote: "s3", TargetPath: "test-bucket/copied.txt"}, progress); err != nil {
		t.Fatal("DAV to S3", err)
	}
	out := filepath.Join(root, "download.txt")
	if err := e.transferFile(ctx, TransferRequest{Remote: "s3", Path: "test-bucket/copied.txt", Local: out}, progress); err != nil {
		t.Fatal("S3 download", err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "network fixture" {
		t.Fatal(fmt.Sprintf("download mismatch: %v", err))
	}
	if err := e.DeleteFile(ctx, "dav", "work/file.txt", 15); err != nil {
		t.Fatal("DAV delete", err)
	}
	if err := e.DeleteFile(ctx, "s3", "test-bucket/copied.txt", 15); err != nil {
		t.Fatal("S3 delete", err)
	}
	t.Log("Actual loopback WebDAV and S3 configuration, read, mkdir, upload, cross-cloud copy, download and delete verified")
}
func TestStorageValidation(t *testing.T) {
	if _, e := storageParameters(StorageConfig{Kind: "s3", Name: "test", Endpoint: "http://192.168.1.1", User: "id", Secret: "secret"}); e == nil {
		t.Fatal("insecure network S3 accepted")
	}
	if _, e := storageParameters(StorageConfig{Kind: "smb", Name: "test", Endpoint: "server/share", User: "u", Secret: "p"}); e == nil {
		t.Fatal("unsafe SMB host accepted")
	}
}
