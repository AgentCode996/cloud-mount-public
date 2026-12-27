package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestSettingsOptIn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "prefs.json")
	s, e := loadSettings(p)
	if e != nil || s.AutoMount != nil || s.UpdateURL != "" {
		t.Fatal(s, e)
	}
	s.AutoMount = &Profile{Drive: "Z:", Remote: "demo", ReadOnly: false}
	if saveSettings(p, s) == nil {
		t.Fatal("accepted write mode restore")
	}
	s.AutoMount.ReadOnly = true
	if e = saveSettings(p, s); e != nil {
		t.Fatal(e)
	}
	r, e := loadSettings(p)
	if e != nil || r.AutoMount == nil || !r.AutoMount.ReadOnly {
		t.Fatal(r, e)
	}
	s.AutoMount = nil
	if e = saveSettings(p, s); e != nil {
		t.Fatal(e)
	}
	r, e = loadSettings(p)
	if e != nil || r.AutoMount != nil {
		t.Fatal(r, e)
	}
}
func TestHTTPSRelease(t *testing.T) {
	data := []byte("synthetic archive")
	sum := sha256.Sum256(data)
	var m ReleaseManifest
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/release.json" {
			json.NewEncoder(w).Encode(m)
		} else if r.URL.Path == "/release.zip" {
			w.Write(data)
		} else {
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	v, e := parseVersion(Version)
	if e != nil {
		t.Fatal(e)
	}
	m = ReleaseManifest{Version: fmt.Sprintf("%d.%d.%d", v[0], v[1]+1, 0), Notes: "测试", URL: server.URL + "/release.zip", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	ctx := context.Background()
	got, e := fetchManifest(ctx, server.Client(), server.URL+"/release.json")
	if e != nil || got != m {
		t.Fatal(got, e)
	}
	if ok, e := newer(got.Version, Version); e != nil || !ok {
		t.Fatal(ok, e)
	}
	dir := t.TempDir()
	p, e := downloadRelease(ctx, server.Client(), got, dir)
	if e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(p)
	if e != nil || string(b) != string(data) {
		t.Fatal(e)
	}
	got.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	if _, e = downloadRelease(ctx, server.Client(), got, dir); e == nil {
		t.Fatal("accepted corrupt release")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatal("partial files left")
	}
	if _, e = fetchManifest(ctx, server.Client(), "http://example.invalid"); e == nil {
		t.Fatal("accepted HTTP")
	}
}
func TestMultipleRestoreProfiles(t *testing.T) {
	p := filepath.Join(t.TempDir(), "prefs.json")
	s := Settings{AutoMounts: []Profile{{Remote: "demo", Drive: "W:", ReadOnly: true}, {Remote: "other", Drive: "X:", ReadOnly: true, Network: true}}}
	if e := saveSettings(p, s); e != nil {
		t.Fatal(e)
	}
	r, e := loadSettings(p)
	if e != nil || len(r.restores()) != 2 || !r.restores()[1].Network {
		t.Fatal(r, e)
	}
	s.AutoMounts = append(s.AutoMounts, Profile{Remote: "demo", Drive: "Y:", ReadOnly: false})
	if e = saveSettings(p, s); e == nil {
		t.Fatal("write restore accepted")
	}
	s.AutoMounts[2] = Profile{Remote: "demo", Drive: "W:", ReadOnly: true}
	if e = saveSettings(p, s); e == nil {
		t.Fatal("duplicate restore accepted")
	}
}
