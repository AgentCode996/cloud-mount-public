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
	trace := newFixtureTrace(t, addr)
	trace.holdPut.Store(true)
	addr = trace.server.URL
	defer func() { t.Log("synthetic backend methods/status/duration:", trace.summary()) }()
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
	profile := Profile{Remote: "fixture", Drive: "W:", ReadOnly: false, CacheGiB: 1}
	diagnostic := os.Getenv("CLOUDMOUNT_WINDOWS_ASYNC_DIAGNOSTIC") == "YES"
	if diagnostic {
		// Test-only reference to old asynchronous policy. Only the synthetic
		// temporary account/unused W: can reach this path.
		if err := e.Start(ctx); err != nil {
			t.Fatal(err)
		}
		params := mountParams(profile)
		params["vfsOpt"].(map[string]any)["WriteBack"] = "5s"
		var result struct{ MountPoint string }
		e.mu.Lock()
		err := e.rc.Call(ctx, "mount/mount", params, &result)
		if err == nil {
			e.active["W:"] = profile
			e.mountPoints["W:"] = "W:"
		}
		e.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
	} else if err := e.Mount(ctx, profile); err != nil {
		t.Fatal(err)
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
		t.Fatalf("remote deletion not verified; oldAsync=%v actual successful backend DELETE=%d", diagnostic, trace.successfulDeletes())
	}
	if trace.successfulDeletes() < 1 {
		t.Fatal("delete not observed at real backend")
	}
	unmounted := false
	if !diagnostic {
		// Close and delete directly, without looking at the fixture or queue
		// in between. No artificial delay or flush polling hides the race.
		immediate := `W:\immediate.txt`
		if er := os.WriteFile(immediate, []byte("immediate fixture"), 0600); er != nil {
			t.Fatal(er)
		}
		if er := os.Remove(immediate); er != nil {
			t.Fatal(er)
		}
		if _, er := os.Stat(filepath.Join(fixture, "immediate.txt")); !os.IsNotExist(er) {
			t.Fatal("immediate deletion not verified")
		}
		if trace.successfulDeletes() < 2 {
			t.Fatal("immediate backend DELETE not observed")
		}
		if os.Getenv("CLOUDMOUNT_WINDOWS_DELETE_FAILURE_TEST") == "YES" {
			rejected := filepath.Join("W:\\", "rejected-delete.txt")
			if err := os.WriteFile(rejected, []byte("failure fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			trace.rejectDelete.Store(true)
			windowsErr := os.Remove(rejected)
			deadline := time.Now().Add(5 * time.Second)
			for e.issues.blocked() == nil && time.Now().Before(deadline) {
				time.Sleep(20 * time.Millisecond)
			}
			trace.rejectDelete.Store(false)
			if b, er := os.ReadFile(filepath.Join(fixture, "rejected-delete.txt")); er != nil || string(b) != "failure fixture" {
				t.Fatal("rejected delete unexpectedly changed backend")
			}
			if e.issues.blocked() == nil {
				t.Fatal("backend delete failure did not produce pending issue")
			}
			records, health := e.issues.snapshot()
			if health != "" || len(records) == 0 {
				t.Fatal("audit record not persisted", health)
			}
			matched := 0
			for _, r := range records {
				if !r.Reviewed && r.Remote == "fixture" && r.Path == "rejected-delete.txt" {
					matched = r.ID
					break
				}
			}
			if matched == 0 {
				t.Fatal("actual synthetic failure association missing")
			}
			if err := e.Unmount(ctx, "W:"); err == nil || !occupied("W:") {
				t.Fatal("unreviewed failed deletion did not prevent safe unmount")
			}
			item, err := e.remoteStat(ctx, "fixture", "rejected-delete.txt")
			if err != nil || item == nil {
				t.Fatal("real remote recheck failed", err)
			}
			if err = e.issues.review(matched); err != nil {
				t.Fatal(err)
			}
			if err = e.Unmount(ctx, "W:"); err != nil {
				t.Fatal("explicit review plus clean cache did not permit safe unmount", err)
			}
			unmounted = true
			if err = e.DeleteFile(ctx, "fixture", "rejected-delete.txt", item.Size); err != nil {
				t.Fatal("explicit verified application deletion failed", err)
			}
			if _, err = os.Stat(filepath.Join(fixture, "rejected-delete.txt")); !os.IsNotExist(err) {
				t.Fatal("verified deletion retained file")
			}
			t.Logf("synthetic backend DELETE/429 may be acknowledged by Windows (os.Remove success=%v); actual failure audit persisted, blocked safe unmount, explicit review and separate verified delete succeeded", windowsErr == nil)
		}
	}
	if !unmounted {
		if er := e.Unmount(ctx, "W:"); er != nil {
			t.Fatal("safe unmount", er)
		}
	}
	for i := 0; i < 50 && occupied("W:"); i++ {
		time.Sleep(200 * time.Millisecond)
	}
	if occupied("W:") {
		t.Fatal("test drive remains occupied")
	}
	t.Log("actual W: WinFsp write/read/edit/delete and safe unmount verified against loopback fixture")
}
