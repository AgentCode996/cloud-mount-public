package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestOpenListSecureConfig(t *testing.T) {
	m := NewOpenListManager(t.TempDir())
	if e := m.configure(); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(m.configPath())
	if e != nil {
		t.Fatal(e)
	}
	var c map[string]any
	if json.Unmarshal(b, &c) != nil {
		t.Fatal("invalid config")
	}
	s := c["scheme"].(map[string]any)
	if s["address"] != "127.0.0.1" || s["https_port"] != float64(-1) || c["force"] != true {
		t.Fatal("unsafe bind")
	}
	s["address"] = "0.0.0.0"
	b, _ = json.Marshal(c)
	if e = os.WriteFile(m.configPath(), b, 0600); e != nil {
		t.Fatal(e)
	}
	if m.configure() == nil {
		t.Fatal("public bind accepted")
	}
}
func TestLiveOpenListManaged(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_OPENLIST_TEST")
	if bin == "" {
		t.Skip("verified official OpenList binary required")
	}
	l, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	_, p, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	m := NewOpenListManager(t.TempDir())
	m.Binary = bin
	m.Port, _ = strconv.Atoi(p)
	ctx, c := context.WithTimeout(context.Background(), 120*time.Second)
	defer c()
	defer m.Stop(ctx)
	const pw = "synthetic-local-test-1234"
	if e = m.Start(ctx, pw); e != nil {
		t.Fatal(e)
	}
	if !m.Running() {
		t.Fatal("service not running")
	}
	body := `{"username":"admin","password":"` + pw + `"}`
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: nil}}
	r, e := client.Post(m.URL()+"/api/auth/login", "application/json", strings.NewReader(body))
	if e != nil {
		t.Fatal(e)
	}
	defer r.Body.Close()
	var out struct {
		Code int
		Data struct{ Token string }
	}
	if e = json.NewDecoder(r.Body).Decode(&out); e != nil || out.Code != 200 || out.Data.Token == "" {
		t.Fatalf("synthetic local login not confirmed (code %d)", out.Code)
	}
	// Add a synthetic local fixture via the official OpenList admin API, never a real cloud account.
	fixture := filepath.Join(m.Root, "synthetic-storage")
	if err := os.Mkdir(fixture, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixture, "fixture.txt"), []byte("openlist bridge fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	addition, _ := json.Marshal(map[string]any{"root_folder_path": fixture})
	payload, _ := json.Marshal(map[string]any{"mount_path": "/fixture", "driver": "Local", "order": 0, "cache_expiration": 1, "addition": string(addition), "remark": "synthetic test only", "webdav_policy": "native_proxy"})
	req, _ := http.NewRequestWithContext(ctx, "POST", m.URL()+"/api/admin/storage/create", strings.NewReader(string(payload)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", out.Data.Token)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal("fixture storage registration", err)
	}
	var created struct{ Code int }
	err = json.NewDecoder(resp.Body).Decode(&created)
	resp.Body.Close()
	if err != nil || created.Code != 200 {
		t.Fatalf("fixture storage not created (code %d)", created.Code)
	}
	choices, err := m.authorizedStorages(ctx, gatewayProvider{Label: "Synthetic", Driver: "Local", Enabled: true}, pw)
	if err != nil || len(choices) != 1 || choices[0].MountPath != "/fixture" {
		t.Fatal("authorized specific-storage list failed", err)
	}
	selected, err := providerStorageEndpoint(m, choices[0].MountPath)
	if err != nil || testDAV(ctx, DAVOpenList, selected, "admin", pw) != nil {
		t.Fatal("selected storage WebDAV verification failed", err)
	}
	if _, err = m.authorizedStorages(ctx, gatewayProvider{Label: "Other", Driver: "Unlisted", Enabled: true}, pw); err == nil {
		t.Fatal("unrelated provider storage leaked")
	}
	rclone := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if rclone != "" {
		engine := NewEngine(rclone, filepath.Join(m.Root, "cm-fixture.conf"), filepath.Join(m.Root, "cm-cache"))
		defer engine.Close(ctx)
		if err := engine.ConfigureDAV(ctx, DAVOpenList, "managed", selected, "admin", pw, false); err != nil {
			t.Fatal("bridge config", err)
		}
		if err = engine.TestSavedRemote(ctx, "managed"); err != nil {
			t.Fatal("bridge root", err)
		}
		list, err := engine.ListEntries(ctx, "managed", "")
		if err != nil || len(list) != 1 || list[0].Name != "fixture.txt" {
			t.Fatal("bridge listing", err)
		}
		dst := filepath.Join(m.Root, "download.txt")
		if err = engine.transferFile(ctx, TransferRequest{Remote: "managed", Path: "fixture.txt", Local: dst}, func(int64, int64, float64) {}); err != nil {
			t.Fatal("bridge download", err)
		}
		if got, err := os.ReadFile(dst); err != nil || string(got) != "openlist bridge fixture" {
			t.Fatal("bridge bytes", err)
		}
		t.Log("Actual managed OpenList → authorized WebDAV → CloudMount directory browse and downloaded fixture bytes verified")
	}
	if e = m.Stop(ctx); e != nil || m.Running() {
		t.Fatal("stop failed", e)
	}
	if _, e = os.Stat(filepath.Join(m.Root, "data", "data.db")); e != nil {
		t.Fatal("isolated data missing")
	}
	if e = m.Start(ctx, ""); e != nil {
		t.Fatal("restart", e)
	}
	if e = m.Stop(ctx); e != nil {
		t.Fatal(e)
	}
	t.Log("Actual official OpenList v4.2.10 isolated loopback startup, synthetic admin authorization, stop and restart verified")
}

func TestBundledOpenListArchive(t *testing.T) {
	archive := os.Getenv("CLOUDMOUNT_OPENLIST_ARCHIVE_TEST")
	if archive == "" {
		t.Skip("requires exact official Windows archive")
	}
	m := NewOpenListManager(t.TempDir())
	m.BundledArchive = archive
	if !m.hasBundled() {
		t.Fatal("missing bundled archive")
	}
	if e := InstallOpenListArchive(archive, m.Binary); e != nil {
		t.Fatal(e)
	}
	if !matchesSHA256(m.Binary, OpenListWindowsSHA) {
		t.Fatal("extracted bytes differ")
	}
	if e := InstallOpenListArchive(archive, m.Binary); e != nil {
		t.Fatal("repeat extraction", e)
	}
	if e := os.Remove(m.Binary); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(m.Binary, []byte("sentinel existing unknown component"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := InstallOpenListArchive(archive, m.Binary); e == nil {
		t.Fatal("unknown component overwritten")
	}
	if b, _ := os.ReadFile(m.Binary); string(b) != "sentinel existing unknown component" {
		t.Fatal("sentinel changed")
	}
}
func TestProviderStorageScope(t *testing.T) {
	m := NewOpenListManager(t.TempDir())
	for _, p := range []string{"/", "/../bad", "/a//b", "/a/./b", "/a\\b", "https://external.example"} {
		if _, e := providerStorageEndpoint(m, p); e == nil {
			t.Fatal("unsafe path accepted")
		}
	}
	if u, e := providerStorageEndpoint(m, "/已授权/网盘"); e != nil || !strings.HasPrefix(u, m.URL()+"/dav/") {
		t.Fatal("valid scope rejected", e)
	}
	if gatewayProviders[4].Enabled || gatewayProviders[5].Enabled || gatewayProviders[6].Enabled {
		t.Fatal("unsupported providers enabled")
	}
}
