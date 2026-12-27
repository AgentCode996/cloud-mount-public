package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type traceEvent struct {
	Method  string
	Status  int
	Elapsed time.Duration
}
type traceRecorder struct {
	http.ResponseWriter
	status int
}

func (w *traceRecorder) WriteHeader(s int) { w.status = s; w.ResponseWriter.WriteHeader(s) }
func (w *traceRecorder) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.ResponseWriter.Write(b)
}

type fixtureTrace struct {
	server       *httptest.Server
	mu           sync.Mutex
	events       []traceEvent
	holdPut      atomic.Bool
	rejectPut    atomic.Bool
	rejectDelete atomic.Bool
}

func newFixtureTrace(t *testing.T, endpoint string) *fixtureTrace {
	t.Helper()
	u, _ := url.Parse(endpoint)
	p := httputil.NewSingleHostReverseProxy(u)
	f := &fixtureTrace{}
	p.ModifyResponse = func(r *http.Response) error {
		if r.Request.Method == "PUT" && f.holdPut.Load() {
			time.Sleep(1500 * time.Millisecond)
		}
		return nil
	}
	f.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rw := &traceRecorder{ResponseWriter: w}
		if (r.Method == "PUT" && f.rejectPut.Load()) || (r.Method == "DELETE" && f.rejectDelete.Load()) {
			rw.WriteHeader(http.StatusTooManyRequests)
		} else {
			p.ServeHTTP(rw, r)
		}
		f.mu.Lock()
		f.events = append(f.events, traceEvent{r.Method, rw.status, time.Since(start)})
		f.mu.Unlock()
	}))
	t.Cleanup(f.server.Close)
	return f
}
func (f *fixtureTrace) summary() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := []string{}
	for _, e := range f.events {
		s = append(s, fmt.Sprintf("%s/%d/%dms", e.Method, e.Status, e.Elapsed.Milliseconds()))
	}
	return strings.Join(s, " ")
}
func (f *fixtureTrace) successfulDeletes() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, e := range f.events {
		if e.Method == "DELETE" && e.Status >= 200 && e.Status < 300 {
			n++
		}
	}
	return n
}
func TestDirtyVFSMetadata(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "vfsMeta", "fixture")
	os.MkdirAll(p, 0700)
	f := filepath.Join(p, "meta")
	os.WriteFile(f, []byte(`{"Dirty":false}`), 0600)
	if e := checkDirtyVFSMetadata(context.Background(), root, p); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(f, []byte(`{"Dirty":true}`), 0600)
	if e := checkDirtyVFSMetadata(context.Background(), root, p); e == nil {
		t.Fatal("dirty cache was accepted")
	}
	if b, _ := os.ReadFile(f); !bytes.Equal(b, []byte(`{"Dirty":true}`)) {
		t.Fatal("cache changed")
	}
	os.WriteFile(f, []byte(`{"Dirty":`), 0600)
	if e := checkDirtyVFSMetadata(context.Background(), root, p); e == nil {
		t.Fatal("corrupt metadata accepted")
	}
	if e := checkDirtyVFSMetadata(context.Background(), root, t.TempDir()); e == nil {
		t.Fatal("external metadata path accepted")
	}
}
func TestLiveVFSWritebackSafety(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified official rclone required")
	}
	d := t.TempDir()
	root := filepath.Join(d, "backend")
	os.Mkdir(root, 0700)
	endpoint := startFixtureServer(t, bin, root, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	trace := newFixtureTrace(t, endpoint)
	trace.holdPut.Store(true)
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 80*time.Second)
	defer c()
	defer e.Close(ctx)
	if err := e.ConfigureDAV(ctx, DAVOpenList, "fixture", trace.server.URL, "fixture", "test-only", false); err != nil {
		t.Fatal(err)
	}
	p := Profile{Remote: "fixture", Drive: "W:", CacheGiB: 1}
	var served struct{ ID, Addr string }
	e.mu.Lock()
	err := e.rc.Call(ctx, "serve/start", map[string]any{"type": "webdav", "fs": "fixture:", "addr": "127.0.0.1:0", "vfsOpt": mountParams(p)["vfsOpt"]}, &served)
	e.mu.Unlock()
	if err != nil || served.ID == "" || !strings.HasPrefix(served.Addr, "127.0.0.1:") {
		t.Fatal("unable to start isolated VFS front", err)
	}
	defer func() {
		cc, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		e.mu.Lock()
		_ = e.rc.Call(cc, "serve/stop", map[string]any{"id": served.ID}, nil)
		e.mu.Unlock()
	}()
	frontend := "http://" + served.Addr
	httpc := &http.Client{Timeout: 30 * time.Second}
	request := func(method, path, data string) int {
		req, _ := http.NewRequestWithContext(ctx, method, frontend+"/"+path, strings.NewReader(data))
		r, er := httpc.Do(req)
		if er != nil {
			t.Fatal("VFS front request failed", er)
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		return r.StatusCode
	}
	if s := request("PUT", "fixture.txt", "first"); s < 200 || s >= 300 {
		t.Fatalf("VFS first PUT status %d", s)
	}
	if s := request("PUT", "fixture.txt", "second"); s < 200 || s >= 300 {
		t.Fatalf("VFS edit PUT status %d", s)
	}
	// Do NOT wait for queue or remote bytes before issuing immediate deletion.
	if s := request("DELETE", "fixture.txt", ""); s < 200 || s >= 300 {
		t.Fatalf("immediate VFS DELETE status %d", s)
	}
	if _, er := os.Stat(filepath.Join(root, "fixture.txt")); !os.IsNotExist(er) || trace.successfulDeletes() != 1 {
		t.Fatalf("actual backend deletion not verified: %s", trace.summary())
	}
	t.Log("synchronous cache close, immediate edit+DELETE, real backend 2xx DELETE:", trace.summary())
	e.mu.Lock()
	er := checkSafeUnmount(ctx, e.rc, p, e.Cache)
	e.mu.Unlock()
	if er != nil {
		t.Fatal("clean cache refused", er)
	}
	// A real failed write may be acknowledged at front protocol even though
	// close fails internally. Cache must be dirty and block safe unmount.
	trace.rejectPut.Store(true)
	status := request("PUT", "failed.txt", "failure fixture")
	e.mu.Lock()
	var stats VFSStats
	er = e.rc.Call(ctx, "vfs/stats", map[string]any{"fs": "fixture:"}, &stats)
	safeErr := checkSafeUnmount(ctx, e.rc, p, e.Cache)
	e.mu.Unlock()
	if er != nil || stats.DiskCache == nil || safeErr == nil {
		t.Fatalf("failed cache write did not block safe unmount; front=%d trace=%s", status, trace.summary())
	}
	if _, er = os.Stat(filepath.Join(root, "failed.txt")); !os.IsNotExist(er) {
		t.Fatal("rejected backend file unexpectedly exists")
	}
	b, _ := json.Marshal(map[string]any{"front_status": status, "pending": stats.DiskCache.UploadsQueued, "uploading": stats.DiskCache.UploadsInProgress, "errors": stats.DiskCache.ErroredFiles})
	t.Log("failed synchronous write refused safe unmount, cache kept; status", string(b))
}

// A synthetic delayed upstream PUT reproduces the vulnerable interval where
// bytes are already stored but the background VFS object's writeback has not
// completed. Diagnostic only: never run against user remotes.
func TestLiveVFSAsyncDeleteDiagnostic(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified official rclone required")
	}
	d := t.TempDir()
	root := filepath.Join(d, "backend")
	os.Mkdir(root, 0700)
	endpoint := startFixtureServer(t, bin, root, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	trace := newFixtureTrace(t, endpoint)
	trace.holdPut.Store(true)
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 45*time.Second)
	defer c()
	defer e.Close(ctx)
	if err := e.ConfigureDAV(ctx, DAVOpenList, "fixture", trace.server.URL, "fixture", "test-only", false); err != nil {
		t.Fatal(err)
	}
	p := Profile{Remote: "fixture", Drive: "W:", CacheGiB: 1}
	opt := mountParams(p)["vfsOpt"].(map[string]any)
	opt["WriteBack"] = "5s"
	var served struct{ ID, Addr string }
	e.mu.Lock()
	err := e.rc.Call(ctx, "serve/start", map[string]any{"type": "webdav", "fs": "fixture:", "addr": "127.0.0.1:0", "vfsOpt": opt}, &served)
	e.mu.Unlock()
	if err != nil || served.ID == "" || !strings.HasPrefix(served.Addr, "127.0.0.1:") {
		t.Fatal("unable to start isolated original VFS", err)
	}
	defer func() {
		cc, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		e.mu.Lock()
		_ = e.rc.Call(cc, "serve/stop", map[string]any{"id": served.ID}, nil)
		e.mu.Unlock()
	}()
	endpoint = "http://" + served.Addr + "/fixture.txt"
	cHTTP := &http.Client{Timeout: 20 * time.Second}
	request := func(method, data string) int {
		req, _ := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(data))
		r, er := cHTTP.Do(req)
		if er != nil {
			t.Fatal(er)
		}
		io.Copy(io.Discard, r.Body)
		r.Body.Close()
		return r.StatusCode
	}
	if s := request("PUT", "async fixture"); s < 200 || s >= 300 {
		t.Fatalf("old VFS PUT failed: %d", s)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(root, "fixture.txt")); string(b) == "async fixture" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("original VFS backend PUT not observed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The delayed response means writeback is still unconfirmed, despite
	// backend bytes being visible. Deliberately delete before it settles.
	status := request("DELETE", "")
	time.Sleep(2 * time.Second)
	_, err = os.Stat(filepath.Join(root, "fixture.txt"))
	residual := err == nil
	t.Logf("original 5s asynchronous VFS: front DELETE=%d backend successful DELETE=%d residual=%v trace=%s", status, trace.successfulDeletes(), residual, trace.summary())
	// Diagnostic behavior may vary across backend timing; fixed mode must pass
	// TestLiveVFSWritebackSafety independently, not depend on reproducing race.
}
