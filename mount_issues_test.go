package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMountIssueParsingPrivacy(t *testing.T) {
	d := t.TempDir()
	m := newMountIssues(filepath.Join(d, "rclone.conf"))
	w := &mountIssueWriter{target: m}
	m.setMount(Profile{Remote: "fixture", Drive: "W:", Path: "root"})
	// Unrelated log with secrets and partial lines are discarded.
	w.Write([]byte("{\"msg\":\"debug credentials=secret-fixture\",\"object\":\"account@example.invalid\"}\n"))
	first := []byte("{\"msg\":\"File.Remove file error: 429 Too Many Requests https://private.example/secret?token=secret-fixture\",\"object\":\"folder/file.txt\"}\n")
	w.Write(first[:12])
	w.Write(first[12:])
	got, health := m.snapshot()
	if health != "" || len(got) != 1 || got[0].Path != "root/folder/file.txt" || got[0].Reason != "服务商限流，删除未确认" || m.blocked() == nil {
		t.Fatal(got, health)
	}
	b, _ := os.ReadFile(m.path)
	if bytes.Contains(b, []byte("secret-fixture")) || bytes.Contains(b, []byte("private.example")) || bytes.Contains(b, []byte("account@example")) {
		t.Fatal("raw log leaked")
	}
	m.setMount(Profile{Remote: "other", Drive: "X:"})
	w.Write([]byte("{\"msg\":\"File.Remove file error: 403 Forbidden\",\"object\":\"folder/file.txt\"}\n"))
	got, _ = m.snapshot()
	if len(got) != 2 || got[1].Remote != "" || got[1].Path != "" {
		t.Fatal("ambiguous mount was incorrectly linked")
	}
	if e := m.review(got[0].ID); e != nil || m.blocked() == nil {
		t.Fatal("partial acknowledgment unblocked all", e)
	}
	if e := m.review(got[1].ID); e != nil || m.blocked() != nil {
		t.Fatal("explicit review failed", e)
	}
	loaded := newMountIssues(filepath.Join(d, "rclone.conf"))
	if loaded.blocked() != nil {
		t.Fatal(loaded.blocked())
	}
	records, _ := loaded.snapshot()
	if len(records) != 2 || !records[1].Reviewed {
		t.Fatal("review not retained")
	}
	if strings.Contains(records[1].label(), "删除成功") && !strings.Contains(records[1].label(), "非删除成功") {
		t.Fatal("review falsely claimed success")
	}
}

func TestLiveMountDeleteIssue(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("official engine required")
	}
	d := t.TempDir()
	root := filepath.Join(d, "backend")
	os.Mkdir(root, 0700)
	trace := newFixtureTrace(t, startFixtureServer(t, bin, root, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only"))
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 45*time.Second)
	defer c()
	defer e.Close(ctx)
	if er := e.ConfigureDAV(ctx, DAVOpenList, "fixture", trace.server.URL, "fixture", "test-only", false); er != nil {
		t.Fatal(er)
	}
	p := Profile{Remote: "fixture", Drive: "W:", CacheGiB: 1}
	e.issues.setMount(p)
	defer e.issues.dropMount("W:")
	var served struct{ ID, Addr string }
	e.mu.Lock()
	er := e.rc.Call(ctx, "serve/start", map[string]any{"type": "webdav", "fs": "fixture:", "addr": "127.0.0.1:0", "vfsOpt": mountParams(p)["vfsOpt"]}, &served)
	e.mu.Unlock()
	if er != nil || served.ID == "" || !strings.HasPrefix(served.Addr, "127.0.0.1:") {
		t.Fatal("isolated VFS front failed", er)
	}
	stop := func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		_ = e.rc.Call(ctx, "serve/stop", map[string]any{"id": served.ID}, nil)
	}
	defer stop()
	request := func(method, data string) int {
		req, _ := http.NewRequestWithContext(ctx, method, "http://"+served.Addr+"/synthetic.txt", strings.NewReader(data))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		return res.StatusCode
	}
	if status := request("PUT", "synthetic"); status < 200 || status >= 300 {
		t.Fatal("seed PUT failed", status)
	}
	trace.rejectDelete.Store(true)
	status := request("DELETE", "")
	trace.rejectDelete.Store(false)
	if b, err := os.ReadFile(filepath.Join(root, "synthetic.txt")); err != nil || string(b) != "synthetic" {
		t.Fatal("rejected backend delete changed file")
	}
	// Capture the actual upstream DEBUG event even if frontend lies about
	// success. Wait for pipe delivery, independent from user data.
	deadline := time.Now().Add(5 * time.Second)
	for e.issues.blocked() == nil && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if e.issues.blocked() == nil {
		t.Fatalf("actual DELETE 429 was not observed; frontend status %d trace %s", status, trace.summary())
	}
	records, health := e.issues.snapshot()
	if health != "" || len(records) == 0 || records[0].Remote != "fixture" || records[0].Path != "synthetic.txt" {
		t.Fatal("actual failure not safely linked", records, health)
	}
	e.mu.Lock()
	e.active["W:"] = p
	e.mountPoints["W:"] = "W:"
	e.mu.Unlock()
	if er := e.Unmount(ctx, "W:"); er == nil {
		t.Fatal("unreviewed record did not block actual engine unmount")
	}
	e.mu.Lock()
	delete(e.active, "W:")
	delete(e.mountPoints, "W:")
	e.mu.Unlock()
	item, err := e.remoteStat(ctx, "fixture", "synthetic.txt")
	if err != nil || item == nil {
		t.Fatal("actual remote recheck failed", err)
	}
	// Explicit review means checked, not deleted. It permits safe unmount;
	// only a separate normal application delete can perform a real mutation.
	if err = e.issues.review(records[0].ID); err != nil {
		t.Fatal(err)
	}
	if e.issues.blocked() != nil {
		t.Fatal("explicit review did not restore eligibility")
	}
	stop()
	e.issues.dropMount("W:")
	if err = e.DeleteFile(ctx, "fixture", "synthetic.txt", item.Size); err != nil {
		t.Fatal("explicit verified application delete failed", err)
	}
	if _, err = os.Stat(filepath.Join(root, "synthetic.txt")); !os.IsNotExist(err) {
		t.Fatal("direct delete not confirmed")
	}
	audit, _ := os.ReadFile(e.issues.path)
	var persisted []MountIssue
	if json.Unmarshal(audit, &persisted) != nil || len(persisted) == 0 || !persisted[0].Reviewed {
		t.Fatal("persistent reviewed record missing")
	}
	t.Log("actual backend DELETE 429 logged by pinned rclone; operation pending; backend rechecked, explicit review retained, separate verified deletion confirmed")
}
