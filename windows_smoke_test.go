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

// Only synthetic writable mount; never set this variable for a real account.
func TestWindowsWritableMountSmoke(t *testing.T) {
	if os.Getenv("CLOUDMOUNT_WINDOWS_WRITE_TEST") != "YES" {
		t.Skip("explicit opt-in for isolated W: writable test")
	}
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if !matchesSHA256(bin, officialEngineSHA256) {
		t.Fatal("official pinned engine required")
	}
	if occupied("W:") {
		t.Fatal("W: in use, no mount")
	}
	root := t.TempDir()
	fixture := filepath.Join(root, "fixture")
	if e := os.Mkdir(fixture, 0700); e != nil {
		t.Fatal(e)
	}
	addr := startFixtureServer(t, bin, fixture, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	e := NewEngine(bin, filepath.Join(root, "test.conf"), filepath.Join(root, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 120*time.Second)
	defer c()
	defer func() {
		cc, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		for _, p := range e.Profiles() {
			if er := e.Unmount(cc, p.Drive); er != nil {
				t.Error("cleanup unmount", er)
			}
		}
		if er := e.Close(cc); er != nil {
			t.Error("cleanup engine", er)
			if e.process != nil && e.process.Process != nil {
				_ = e.process.Process.Kill()
			}
		}
		if occupied("W:") {
			t.Error("test drive remains occupied")
		}
	}()
	if er := e.ConfigureDAV(ctx, DAVOpenList, "fixture", addr, "fixture", "test-only", false); er != nil {
		t.Fatal(er)
	}
	if er := e.Mount(ctx, Profile{Remote: "fixture", Drive: "W:", ReadOnly: false, CacheGiB: 1}); er != nil {
		t.Fatal(er)
	}
	for i := 0; i < 60 && !occupied("W:"); i++ {
		time.Sleep(200 * time.Millisecond)
	}
	if !occupied("W:") {
		t.Fatal("W: did not appear")
	}
	mounted := "W:\\synthetic.txt"
	actual := filepath.Join(fixture, "synthetic.txt")
	waitContents := func(want string) {
		t.Helper()
		for i := 0; i < 150; i++ {
			b, er := os.ReadFile(actual)
			if er == nil && string(b) == want {
				return
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatal("writeback did not complete")
	}
	if er := os.WriteFile(mounted, []byte("original fixture"), 0600); er != nil {
		t.Fatal(er)
	}
	waitContents("original fixture")
	if got, er := os.ReadFile(mounted); er != nil || string(got) != "original fixture" {
		t.Fatal("mounted read failed", er)
	}
	if er := os.WriteFile(mounted, []byte("edited fixture"), 0600); er != nil {
		t.Fatal(er)
	}
	waitContents("edited fixture")
	if er := os.Remove(mounted); er != nil {
		t.Fatal(er)
	}
	for i := 0; i < 100; i++ {
		if _, er := os.Stat(actual); os.IsNotExist(er) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, er := os.Stat(actual); !os.IsNotExist(er) {
		t.Fatal("remote deletion not verified")
	}
	if er := e.Unmount(ctx, "W:"); er != nil {
		t.Fatal("safe unmount", er)
	}
	for i := 0; i < 50 && occupied("W:"); i++ {
		time.Sleep(200 * time.Millisecond)
	}
	if occupied("W:") {
		t.Fatal("test drive remains occupied")
	}
	t.Log("actual W: WinFsp write/read/edit/delete and safe unmount verified against loopback fixture")
}
