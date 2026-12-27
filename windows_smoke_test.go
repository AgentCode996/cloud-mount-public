//go:build windows

package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestWindowsMountSmoke(t *testing.T) {
	if os.Getenv("CLOUDMOUNT_WINDOWS_MOUNT_TEST") != "YES" {
		t.Skip("Explicit opt-in required; uses W: and X: with a synthetic loopback-only fixture")
	}
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if !matchesSHA256(bin, officialEngineSHA256) {
		t.Fatal("Official pinned Windows rclone binary required")
	}
	for _, drive := range []string{"W:", "X:"} {
		if occupied(drive) {
			t.Fatal("test drive already occupied, no mount")
		}
	}
	d := t.TempDir()
	fixture := filepath.Join(d, "fixture")
	if err := os.Mkdir(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	want := []byte("CloudMount isolated Windows read-only fixture\n")
	if err := os.WriteFile(filepath.Join(fixture, "fixture.txt"), want, 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	cfg := filepath.Join(d, "test.conf")
	if err = os.WriteFile(cfg, []byte("[fixture]\ntype = webdav\nurl = http://"+addr+"/\nvendor = other\n"), 0600); err != nil {
		t.Fatal(err)
	}
	server := exec.Command(bin, "serve", "webdav", fixture, "--addr", addr, "--read-only", "--config", cfg)
	configureChild(server, false)
	server.Env = safeEnv(map[string]string{"RCLONE_CACHE_DIR": filepath.Join(d, "server-cache"), "RCLONE_CONFIG": cfg})
	if err = server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Process.Kill(); _ = server.Wait() }()
	httpClient := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}}
	ready := false
	for i := 0; i < 50; i++ {
		r, e := httpClient.Get("http://" + addr + "/fixture.txt")
		if e == nil {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
			r.Body.Close()
			if string(b) == string(want) {
				ready = true
				break
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !ready {
		t.Fatal("loopback fixture did not respond")
	}
	e := NewEngine(bin, cfg, filepath.Join(d, "engine-cache"))
	defer func() {
		ctx, c := context.WithTimeout(context.Background(), 20*time.Second)
		defer c()
		for _, p := range e.Profiles() {
			if err := e.Unmount(ctx, p.Drive); err != nil {
				t.Error("cleanup unmount:", err)
			}
		}
		if err := e.Close(ctx); err != nil {
			t.Error("cleanup engine:", err)
			if e.process != nil && e.process.Process != nil {
				_ = e.process.Process.Kill()
			}
		}
		for _, drive := range []string{"W:", "X:"} {
			if occupied(drive) {
				t.Error("test letter remains occupied:", drive)
			}
		}
	}()
	for i, drive := range []string{"W:", "X:"} {
		ctx, c := context.WithTimeout(context.Background(), 60*time.Second)
		err := e.Mount(ctx, Profile{Remote: "fixture", Drive: drive, Network: i == 1, ReadOnly: true, CacheGiB: 5})
		c()
		if err != nil {
			t.Fatal("actual Engine.Mount:", err)
		}
		for tries := 0; tries < 50 && !occupied(drive); tries++ {
			time.Sleep(200 * time.Millisecond)
		}
		if !occupied(drive) {
			t.Fatal("WinFsp test letter did not appear")
		}
		got, err := os.ReadFile(drive + "\\fixture.txt")
		if err != nil || string(got) != string(want) {
			t.Fatal("fixture read failed", err)
		}
		dtype, _, _ := kernel32.NewProc("GetDriveTypeW").Call(ptr(drive + "\\"))
		expected := uintptr(3 + i)
		if dtype != expected {
			t.Fatal(fmt.Sprintf("mode mismatch: %d != %d", dtype, expected))
		}
		t.Logf("Actual %s WinFsp mode=%d, %d synthetic bytes verified", drive, dtype, len(got))
		ctx, c = context.WithTimeout(context.Background(), 20*time.Second)
		err = e.Unmount(ctx, drive)
		c()
		if err != nil {
			t.Fatal(err)
		}
		for tries := 0; tries < 50 && occupied(drive); tries++ {
			time.Sleep(200 * time.Millisecond)
		}
		if occupied(drive) {
			t.Fatal("drive remains after unmount")
		}
		t.Logf("%s safely unmounted", drive)
	}
}
