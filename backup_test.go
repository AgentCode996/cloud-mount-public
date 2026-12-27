package main

import (
	"context"
	"crypto/sha256"
	"fmt"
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

func TestBackupPlanValidation(t *testing.T) {
	p := BackupPlan{ID: "backup-1", SourceRemote: "source", SourcePath: "folder", TargetRemote: "target", TargetPath: "backup", IntervalHours: 24, Enabled: true, Next: time.Now().Add(-time.Hour)}
	if e := validateBackup(p); e != nil || !dueBackup(p, time.Now(), nil) {
		t.Fatal(e)
	}
	if dueBackup(p, time.Now(), []TransferJob{{State: "失败", Request: TransferRequest{Backup: &p}}}) {
		t.Fatal("failure auto retried")
	}
	p.TargetRemote = "source"
	p.TargetPath = "folder/sub"
	if validateBackup(p) == nil {
		t.Fatal("nested target accepted")
	}
	p.TargetRemote = "target"
	p.TargetPath = "../bad"
	if validateBackup(p) == nil {
		t.Fatal("traversal accepted")
	}
	if validateLimits(TransferLimits{9, 0, 0, 20}) == nil {
		t.Fatal("unbounded settings accepted")
	}
	got := strings.Join(defaultLimits().args(), " ")
	if !strings.Contains(got, "--tpslimit-burst 1") || !strings.Contains(got, "1024k:2048k") {
		t.Fatal(got)
	}
}
func TestReadOnlyBackoff(t *testing.T) {
	var requests atomic.Int32
	now := time.Now()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(429)
			return
		}
		w.WriteHeader(200)
	}))
	defer s.Close()
	ctx, c := context.WithTimeout(context.Background(), 6*time.Second)
	defer c()
	res, e := readWithBackoff(ctx, s.Client(), func() (*http.Request, error) { return http.NewRequestWithContext(ctx, "GET", s.URL, nil) })
	if e != nil || res.StatusCode != 200 || requests.Load() != 2 || time.Since(now) < 2*time.Second {
		t.Fatal("did not honor Retry-After", e)
	}
	res.Body.Close()
	if _, ok := retryAfter("3600", 0, time.Now()); ok {
		t.Fatal("must not shorten long provider delay")
	}
	if _, e = readWithBackoff(ctx, s.Client(), func() (*http.Request, error) { return http.NewRequestWithContext(ctx, "POST", s.URL, nil) }); e == nil {
		t.Fatal("mutation auto retried")
	}
}
func TestLiveIncrementalBackup(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("actual official engine required")
	}
	d := t.TempDir()
	src := filepath.Join(d, "src")
	dav := filepath.Join(d, "dav")
	s3 := filepath.Join(d, "s3")
	for _, p := range []string{src, dav, filepath.Join(s3, "test-bucket")} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	a := filepath.Join(src, "same.txt")
	if e := os.WriteFile(a, []byte("AAAA"), 0600); e != nil {
		t.Fatal(e)
	}
	w := startFixtureServer(t, bin, dav, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	u, _ := url.Parse(w)
	proxy := httputil.NewSingleHostReverseProxy(u)
	var copyCount atomic.Int32
	var rejectCopy atomic.Bool
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "COPY" {
			copyCount.Add(1)
			if rejectCopy.Load() {
				w.WriteHeader(http.StatusNotImplemented)
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	defer proxyServer.Close()
	w = proxyServer.URL
	x := startFixtureServer(t, bin, s3, "s3", "--auth-key", "fixture-access,fixture-secret")
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	e.Limits = TransferLimits{1, 2048, 4096, 5}
	ctx, c := context.WithTimeout(context.Background(), 2*time.Minute)
	defer c()
	defer e.Close(ctx)
	if er := e.ConfigureDAV(ctx, DAVOpenList, "dav", w, "fixture", "test-only", false); er != nil {
		t.Fatal(er)
	}
	if er := e.ConfigureStorage(ctx, StorageConfig{Kind: "s3", Name: "s3", Endpoint: x, User: "fixture-access", Secret: "fixture-secret"}); er != nil {
		t.Fatal(er)
	}
	p := BackupPlan{ID: "plan-one", SourceLocal: src, TargetRemote: "dav", TargetPath: "backup", IntervalHours: 24}
	progress := func(int64, int64, float64) {}
	run := func(expect string) {
		s, er := e.runBackup(ctx, p, progress)
		if er != nil || !strings.Contains(s, expect) {
			t.Fatalf("backup %q: %s %v", expect, s, er)
		}
	}
	run("新增 1")
	run("相同跳过 1")
	// Same length, changed bytes must not be mistaken as duplicate.
	if er := os.WriteFile(a, []byte("BBBB"), 0600); er != nil {
		t.Fatal(er)
	}
	run("新版本 1")
	run("相同跳过 1")
	old, _ := os.ReadFile(filepath.Join(dav, "backup", "same.txt"))
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("BBBB")))
	changed, _ := os.ReadFile(filepath.Join(dav, "backup", ".cloudmount-versions", sum, "same.txt"))
	if string(old) != "AAAA" || string(changed) != "BBBB" {
		t.Fatal("old version overwritten or new version missing")
	}
	// Source deletion must not remove previous destination contents.
	if er := os.Remove(a); er != nil {
		t.Fatal(er)
	}
	run("新增 0")
	if b, _ := os.ReadFile(filepath.Join(dav, "backup", "same.txt")); string(b) != "AAAA" {
		t.Fatal("target deleted")
	}
	// Authorized cloud-to-cloud backup: back up a separate ordinary folder.
	if er := os.WriteFile(a, []byte("cross"), 0600); er != nil {
		t.Fatal(er)
	}
	if er := e.transferFile(ctx, TransferRequest{Remote: "dav", Path: "cloudsource/file", Local: a, Upload: true}, progress); er != nil {
		t.Fatal(er)
	}
	p = BackupPlan{ID: "plan-two", SourceRemote: "dav", SourcePath: "cloudsource", TargetRemote: "s3", TargetPath: "test-bucket/copied", IntervalHours: 24}
	run("新增 1")
	run("相同跳过 1")
	if b, _ := os.ReadFile(filepath.Join(s3, "test-bucket", "copied", "file")); string(b) != "cross" {
		t.Fatal("cross-cloud backed up incorrectly")
	}
	// Same-scope equal content may use the backend copy operation; it never
	// searches other accounts or enables cross-config server copy.
	os.WriteFile(filepath.Join(src, "another.txt"), []byte("cross"), 0600)
	p = BackupPlan{ID: "plan-three", SourceLocal: src, TargetRemote: "dav", TargetPath: "duplicate-fixture", IntervalHours: 24}
	summary, err := e.runBackup(ctx, p, progress)
	if err != nil || !strings.Contains(summary, "新增 2") {
		t.Fatal("duplicate backup failed", err)
	}
	for _, f := range []string{"same.txt", "another.txt"} {
		if b, _ := os.ReadFile(filepath.Join(dav, "duplicate-fixture", f)); string(b) != "cross" {
			t.Fatal("duplicate bytes incorrect")
		}
	}
	t.Logf("Actual local→WebDAV and WebDAV→S3 incremental backup; same-size versioning, target retained, SHA verified; observed WebDAV COPY=%d, same-scope reuse only", copyCount.Load())
	rejectCopy.Store(true)
	p.TargetPath = "fallback-fixture"
	summary, err = e.runBackup(ctx, p, progress)
	if err != nil || !strings.Contains(summary, "新增 2") {
		t.Fatal("official COPY unavailable; safe normal fallback failed", err)
	}
	for _, f := range []string{"same.txt", "another.txt"} {
		if b, _ := os.ReadFile(filepath.Join(dav, "fallback-fixture", f)); string(b) != "cross" {
			t.Fatal("fallback bytes incorrect")
		}
	}
	t.Log("Actual backend COPY rejected with HTTP 501; ordinary transmission fallback and target SHA verification succeeded")

}

func TestLiveRcloneLimits(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified local engine required")
	}
	d := t.TempDir()
	root := filepath.Join(d, "webdav")
	os.Mkdir(root, 0700)
	os.WriteFile(filepath.Join(root, "fixture.txt"), []byte("fixture"), 0600)
	endpoint := startFixtureServer(t, bin, root, "webdav", "--baseurl", "/dav", "--user", "fixture", "--pass", "test-only")
	u, _ := url.Parse(endpoint)
	proxy := httputil.NewSingleHostReverseProxy(u)
	var mu sync.Mutex
	var stamps []time.Time
	var throttle atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		stamps = append(stamps, time.Now())
		mu.Unlock()
		if throttle.CompareAndSwap(true, false) {
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(429)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer server.Close()
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	e.Limits = TransferLimits{3, 1024, 2048, 4}
	ctx, c := context.WithTimeout(context.Background(), 45*time.Second)
	defer c()
	defer e.Close(ctx)
	if er := e.ConfigureDAV(ctx, DAVOpenList, "dav", server.URL, "fixture", "test-only", false); er != nil {
		t.Fatal(er)
	}
	for i := 0; i < 4; i++ {
		if _, er := e.ListEntries(ctx, "dav", ""); er != nil {
			t.Fatal(er)
		}
	}
	mu.Lock()
	seen := append([]time.Time(nil), stamps...)
	mu.Unlock()
	if len(seen) < 4 || seen[len(seen)-1].Sub(seen[0]) < time.Duration(len(seen)-1)*350*time.Millisecond {
		t.Fatalf("actual rclone RC traffic was not restricted: %d events", len(seen))
	}
	// Unknown backend Retry-After must not cause blind aggressive replay.
	throttle.Store(true)
	mu.Lock()
	before := len(stamps)
	mu.Unlock()
	if _, er := e.ListEntries(ctx, "dav", ""); er == nil {
		t.Fatal("throttled backend incorrectly reported success")
	}
	time.Sleep(time.Second)
	mu.Lock()
	after := len(stamps)
	mu.Unlock()
	if after-before != 1 {
		t.Fatalf("backend retry limit breached: %d", after-before)
	}
	var cfg map[string]map[string]any
	e.mu.Lock()
	er := e.rc.Call(ctx, "options/get", nil, &cfg)
	e.mu.Unlock()
	if er != nil {
		t.Fatal(er)
	}
	main := cfg["main"]
	if main == nil {
		main = cfg["config"]
	}
	// Official RC reports configured values, not just UI.
	if fmt.Sprint(main["Transfers"]) != "3" || fmt.Sprint(main["TPSLimit"]) != "2" {
		t.Fatalf("rclone effective concurrency/TPS mismatch; options map present=%v", main != nil)
	}
	// Activate the daemon and actual task subprocess simultaneously.
	time.Sleep(2 * time.Second)
	src := filepath.Join(d, "upload.txt")
	os.WriteFile(src, []byte("combined"), 0600)
	mu.Lock()
	stamps = nil
	mu.Unlock()
	results := make(chan error, 2)
	go func() {
		for i := 0; i < 5; i++ {
			if _, err := e.ListEntries(ctx, "dav", ""); err != nil {
				results <- err
				return
			}
		}
		results <- nil
	}()
	go func() {
		results <- e.runTransferCommand(ctx, []string{"copyto", src, "dav:upload.txt", "--config", e.Config, "--immutable", "--use-json-log"}, func(int64, int64, float64) {})
	}()
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	mu.Lock()
	combined := append([]time.Time(nil), stamps...)
	mu.Unlock()
	elapsed := combined[len(combined)-1].Sub(combined[0]).Seconds()
	if len(combined) < 6 || float64(len(combined)) > elapsed*4+4 {
		t.Fatalf("combined budget not conservative: %d requests / %.2fs", len(combined), elapsed)
	}
	t.Logf("actual rclone daemon + task subprocess combined: %d requests in %.2fs, configured total 4 req/s, bounded burst; 429 stops after one attempt", len(combined), elapsed)
}

func TestBackupPlanPersistenceAndCancel(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "preferences.json")
	p := BackupPlan{ID: "persist", SourceLocal: d, TargetRemote: "target", TargetPath: "backup", IntervalHours: 6, Enabled: true, Next: time.Now().Add(-time.Hour)}
	s := Settings{BackupPlans: []BackupPlan{p}, Limits: TransferLimits{3, 512, 1024, 4}}
	if e := saveSettings(path, s); e != nil {
		t.Fatal(e)
	}
	got, e := loadSettings(path)
	if e != nil || len(got.BackupPlans) != 1 || got.Limits != s.Limits || !dueBackup(got.BackupPlans[0], time.Now(), nil) {
		t.Fatal("settings roundtrip", e)
	}
	q := NewPersistentTransferQueue(NewEngine("", "", ""), filepath.Join(d, "tasks.json"))
	q.running = true
	id, e := q.Enqueue(TransferRequest{Backup: &p})
	if e != nil {
		t.Fatal(e)
	}
	if _, e := q.Enqueue(TransferRequest{Backup: &p}); e == nil {
		t.Fatal("duplicate queued plan accepted")
	}
	if e = q.Cancel(id); e != nil {
		t.Fatal(e)
	}
	q = NewPersistentTransferQueue(NewEngine("", "", ""), filepath.Join(d, "tasks.json"))
	jobs := q.Snapshot()
	if len(jobs) != 1 || jobs[0].State != "中断" || dueBackup(p, time.Now(), jobs) {
		t.Fatal("cancel or no automatic retry failed")
	}
}

func TestLiveBackupQueueCancel(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified local engine required")
	}
	d := t.TempDir()
	src := filepath.Join(d, "src")
	dst := filepath.Join(d, "dst")
	os.Mkdir(src, 0700)
	os.Mkdir(dst, 0700)
	content := make([]byte, 2<<20)
	for i := range content {
		content[i] = byte(i % 251)
	}
	file := filepath.Join(src, "file")
	if e := os.WriteFile(file, content, 0600); e != nil {
		t.Fatal(e)
	}
	cfg := filepath.Join(d, "rclone.conf")
	os.WriteFile(cfg, []byte("[target]\ntype = alias\nremote = "+dst+"\n"), 0600)
	e := NewEngine(bin, cfg, filepath.Join(d, "cache"))
	e.Limits = TransferLimits{1, 128, 128, 5}
	ctx, c := context.WithTimeout(context.Background(), 45*time.Second)
	defer c()
	defer e.Close(ctx)
	q := NewPersistentTransferQueue(e, filepath.Join(d, "tasks.json"))
	p := BackupPlan{ID: "cancel-plan", SourceLocal: src, TargetRemote: "target", TargetPath: "safe", IntervalHours: 24}
	id, err := q.Enqueue(TransferRequest{Backup: &p})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		jobs := q.Snapshot()
		if len(jobs) > 0 && jobs[0].State == "执行中" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("queue did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err = q.Cancel(id); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(10 * time.Second)
	for q.Busy() {
		if time.Now().After(deadline) {
			t.Fatal("cancel not completed")
		}
		time.Sleep(20 * time.Millisecond)
	}
	jobs := q.Snapshot()
	if jobs[0].State != "中断" {
		t.Fatal("running task cancel state", jobs[0].State)
	}
	if b, er := os.ReadFile(file); er != nil || len(b) != len(content) {
		t.Fatal("source changed after cancel")
	}
	q = NewPersistentTransferQueue(e, filepath.Join(d, "tasks.json"))
	if q.Snapshot()[0].State != "中断" {
		t.Fatal("cancel history not persisted")
	}
	// Explicit retry at a faster allowed setting, preserving original data.
	e.mu.Lock()
	e.Limits = TransferLimits{1, 2048, 4096, 5}
	e.mu.Unlock()
	if err = q.Retry(id); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(30 * time.Second)
	for q.Busy() {
		if time.Now().After(deadline) {
			t.Fatal("retry timeout")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if q.Snapshot()[0].State != "完成" || q.Snapshot()[0].Attempts != 2 {
		t.Fatal("manual retry failed", q.Snapshot()[0].Error)
	}
	if b, er := os.ReadFile(filepath.Join(dst, "safe", "file")); er != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != fmt.Sprintf("%x", sha256.Sum256(content)) {
		t.Fatal("retry bytes incorrect")
	}
}
