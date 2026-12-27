package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPresetNormalization(t *testing.T) {
	for _, tc := range []struct {
		p       DAVPreset
		in, out string
	}{{DAVOpenList, "", "http://127.0.0.1:5244/dav/"}, {DAVOpenList, "http://localhost:5244", "http://127.0.0.1:5244/dav/"}, {DAVOpenList, "http://[::1]:5244/dav", "http://[::1]:5244/dav/"}, {DAVOpenList, "https://cloud.example/prefix", "https://cloud.example/prefix/dav/"}, {DAVOpenList, "https://cloud.example/prefix/dav/", "https://cloud.example/prefix/dav/"}, {DAVOpenList, "https://cloud.example/@manage", "https://cloud.example/dav/"}, {DAVNutstore, "", nutstoreDAV}, {DAVGeneric, "https://example.invalid/custom", "https://example.invalid/custom"}} {
		if got, e := normalizeDAV(tc.p, tc.in); e != nil || got != tc.out {
			t.Fatalf("%q %q %v", tc.in, got, e)
		}
	}
	for _, tc := range []struct {
		p DAVPreset
		s string
	}{{DAVOpenList, "http://192.168.1.2:5244"}, {DAVOpenList, "http://localhost.evil.example"}, {DAVOpenList, "https://user:pass@host/dav"}, {DAVOpenList, "https://host/path?token=secret"}, {DAVOpenList, "https://host/a/%2e%2e/"}, {DAVNutstore, "https://evil.example/dav"}, {DAVGeneric, "http://127.0.0.1/dav"}} {
		if _, e := normalizeDAV(tc.p, tc.s); e == nil {
			t.Fatal("accepted", tc.s)
		}
	}
	if got, e := openListManagement("https://cloud.example/prefix/dav/"); e != nil || got != "https://cloud.example/prefix/@manage" {
		t.Fatal(got, e)
	}
}

const responseDAV = `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`

func TestDAVConnectionNoRedirect(t *testing.T) {
	var leaked bool
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = true; w.WriteHeader(200) }))
	defer trap.Close()
	mode := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PROPFIND" || r.Header.Get("Depth") != "0" || r.URL.Path != "/dav/" {
			t.Errorf("unexpected request")
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != "synthetic" || p != "test-pass" {
			t.Error("credentials mismatched")
		}
		switch mode {
		case 0:
			w.WriteHeader(207)
			w.Write([]byte(responseDAV))
		case 1:
			http.Redirect(w, r, trap.URL, 302)
		case 2:
			w.WriteHeader(401)
		case 3:
			w.WriteHeader(207)
			w.Write([]byte(strings.ReplaceAll(responseDAV, "200 OK", "403 Forbidden")))
		case 4:
			w.WriteHeader(207)
			w.Write([]byte("not xml"))
		}
	}))
	defer srv.Close()
	if e := testDAV(context.Background(), DAVOpenList, srv.URL, "synthetic", "test-pass"); e != nil {
		t.Fatal(e)
	}
	for mode = 1; mode <= 4; mode++ {
		if e := testDAV(context.Background(), DAVOpenList, srv.URL, "synthetic", "test-pass"); e == nil {
			t.Fatal("expected failure", mode)
		}
	}
	if leaked {
		t.Fatal("redirect target contacted")
	}
}
