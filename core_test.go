package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeRC struct {
	result string
	err    error
}

func (f fakeRC) Call(_ context.Context, method string, in map[string]any, out any) error {
	if method != "vfs/stats" {
		return errors.New("unexpected method")
	}
	if f.err != nil {
		return f.err
	}
	return json.Unmarshal([]byte(f.result), out)
}
func TestProfileValidation(t *testing.T) {
	p, e := validateProfile(Profile{Remote: "授权云盘", Path: "folder\\docs", Drive: "z"}, []string{"授权云盘"})
	if e != nil || p.Drive != "Z:" || p.Path != "folder/docs" || p.CacheGiB != 5 {
		t.Fatalf("%+v %v", p, e)
	}
	for _, bad := range []Profile{{Remote: "unknown", Drive: "Z:"}, {Remote: "授权云盘", Drive: "C:"}, {Remote: "授权云盘", Drive: "Z:", Path: "x\n"}, {Remote: "--config", Drive: "Z:"}} {
		if _, e := validateProfile(bad, []string{"授权云盘"}); e == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}
func TestMountModes(t *testing.T) {
	for _, n := range []bool{false, true} {
		p := Profile{Remote: "demo", Drive: "Z:", Network: n, ReadOnly: true, CacheGiB: 5}
		m := mountParams(p)
		if _, exists := m["mountType"]; exists {
			t.Fatal("must not hard-code platform mount type")
		}
		if m["mountOpt"].(map[string]any)["NetworkMode"] != n || m["vfsOpt"].(map[string]any)["ReadOnly"] != true {
			t.Fatal(m)
		}
		p.ReadOnly = false
		if mountParams(p)["vfsOpt"].(map[string]any)["WriteBack"] != "0s" {
			t.Fatal("writable close must commit synchronously")
		}
		if mountParams(p)["vfsOpt"].(map[string]any)["CacheMode"] != "writes" {
			t.Fatal("missing write cache")
		}
	}
}
func TestSafeUnmount(t *testing.T) {
	p := Profile{Remote: "demo"}
	for _, s := range []string{`{}`, `{"diskCache":{"uploadsQueued":1}}`, `{"diskCache":{"uploadsInProgress":2}}`, `{"diskCache":{"erroredFiles":1}}`} {
		if checkSafeUnmount(context.Background(), fakeRC{result: s}, p) == nil {
			t.Fatal("accepted", s)
		}
	}
	if checkSafeUnmount(context.Background(), fakeRC{result: `{"diskCache":{}}`}, p) != nil {
		t.Fatal("empty cache rejected")
	}
	if checkSafeUnmount(context.Background(), fakeRC{err: errors.New("offline")}, p) == nil {
		t.Fatal("offline accepted")
	}
	p.ReadOnly = true
	if checkSafeUnmount(context.Background(), fakeRC{err: errors.New("offline")}, p) != nil {
		t.Fatal("readonly needs no writes check")
	}
}
func TestRemoteNames(t *testing.T) {
	r := parseRemotes([]byte("foo:\nfoo:\n合法:\n--abc:\ninvalid!!:\n"))
	if strings.Join(r, ",") != "foo,合法" {
		t.Fatal(r)
	}
}
func TestLiveRclone(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified local rclone binary required")
	}
	d := t.TempDir()
	fixture := filepath.Join(d, "fixture")
	if err := os.MkdirAll(filepath.Join(fixture, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "plain.txt"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(d, "rclone.conf")
	if e := os.WriteFile(cfg, []byte("[demo]\ntype = alias\nremote = "+fixture+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	e := NewEngine(bin, cfg, filepath.Join(d, "cache"))
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	r, err := e.Remotes(ctx)
	if err != nil || len(r) != 1 || r[0] != "demo" {
		t.Fatalf("%v %v", r, err)
	}
	if err = e.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer e.Close(ctx)
	var out map[string]any
	if err = e.rc.Call(ctx, "mount/listmounts", nil, &out); err != nil {
		t.Fatal(err)
	}
	t.Log("real rclone authenticated mount/listmounts:", out)
	if err = e.TestSavedRemote(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	dirs, err := e.BrowseDirs(ctx, "demo", "")
	if err != nil || len(dirs) != 1 || dirs[0] != "sub" {
		t.Fatalf("unexpected dirs %v %v", dirs, err)
	}
	entries, err := e.ListEntries(ctx, "demo", "")
	if err != nil || len(entries) != 2 || !entries[0].IsDir || entries[0].Name != "sub" || entries[1].Name != "plain.txt" || entries[1].Size != 7 {
		t.Fatalf("unexpected entries: %+v %v", entries, err)
	}
	if _, err = e.ListEntries(ctx, "demo", "../"); err == nil {
		t.Fatal("unsafe entry path accepted")
	}
	stats, err := e.StatusSnapshot(ctx)
	if err != nil || len(stats.Mounts) != 0 || stats.Bytes < 0 {
		t.Fatalf("real stats: %+v %v", stats, err)
	}
	t.Log("actual RC operations/list file and folder metadata and core/stats validated")
	if _, err = e.BrowseDirs(ctx, "demo", "../"); err == nil {
		t.Fatal("path traversal accepted")
	}
	if err = e.CreateDAV(ctx, "davtest", "https://example.invalid/dav", "dummy-user", "dummy-password-123"); err != nil {
		t.Fatal(err)
	}
	r, err = e.Remotes(ctx)
	if err != nil || len(r) != 2 {
		t.Fatalf("DAV config not persisted: %v %v", r, err)
	}
	content, err := os.ReadFile(cfg)
	if err != nil || strings.Contains(string(content), "dummy-password-123") {
		t.Fatal("password was not obscured")
	}
	if e.CreateDAV(ctx, "davtest", "https://example.invalid", "dummy", "dummy") == nil {
		t.Fatal("duplicate remote overwritten")
	}
	if err = e.ConfigureDAV(ctx, DAVOpenList, "davtest", "http://127.0.0.1:5244", "dummy-user", "dummy-replacement-pass", true); err != nil {
		t.Fatal("actual config/update:", err)
	}
	content, err = os.ReadFile(cfg)
	if err != nil || !strings.Contains(string(content), "http://127.0.0.1:5244/dav/") || strings.Contains(string(content), "dummy-replacement-pass") {
		t.Fatal("update failed or password plaintext")
	}
	if err = e.DeleteRemote(ctx, "davtest"); err != nil {
		t.Fatal("actual config/delete:", err)
	}
	r, err = e.Remotes(ctx)
	if err != nil || len(r) != 1 || r[0] != "demo" {
		t.Fatal("unexpected remotes after removal", r, err)
	}
	if err = e.Close(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestDAVValidation(t *testing.T) {
	for _, s := range []string{"http://host/dav", "https://user:pass@host/dav", "https://host/?key=token", "https:///dav"} {
		if validateDAV("remote", s) == nil {
			t.Fatal(s)
		}
	}
	if validateDAV("remote", "https://host/dav") != nil {
		t.Fatal("valid HTTPS URL rejected")
	}
}

func TestEngineSHA256(t *testing.T) {
	p := filepath.Join(t.TempDir(), "engine.bin")
	if err := os.WriteFile(p, []byte("test-engine"), 0600); err != nil {
		t.Fatal(err)
	}
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte("test-engine")))
	if !matchesSHA256(p, expected) {
		t.Fatal("matching checksum rejected")
	}
	if matchesSHA256(p, strings.Repeat("0", 64)) || matchesSHA256("", expected) || matchesSHA256(p+".missing", expected) {
		t.Fatal("invalid engine checksum or path accepted")
	}
}

func TestDrivePointNormalization(t *testing.T) {
	if normalizedDrive("w:\\") != "W:" || normalizedDrive("x:") != "X:" {
		t.Fatal("normalization failed")
	}
}
