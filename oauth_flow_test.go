package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOAuthValidation(t *testing.T) {
	for _, kind := range []string{"onedrive", "drive", "dropbox"} {
		a, e := oauthName(kind)
		b, _ := oauthName(kind)
		if e != nil || a == b || !validName(a) {
			t.Fatal("invalid auto name")
		}
	}
	for _, x := range []string{"https://example.com/auth?state=x", "http://127.0.0.1.example/auth?state=x", "http://127.0.0.1:1234/other", "http://user@127.0.0.1:1234/auth"} {
		if validCallback(x) {
			t.Fatal("unsafe callback accepted")
		}
	}
	if !validCallback("http://127.0.0.1:53682/auth?state=test") {
		t.Fatal("valid loopback rejected")
	}
	if validateOAuthAnswer(&OAuthOption{Name: "config_token", Type: "string"}, "test") == nil {
		t.Fatal("token input allowed")
	}
	if validateOAuthAnswer(&OAuthOption{Name: "client_secret", Type: "string", IsPassword: true}, "test") != nil {
		t.Fatal("custom client secret rejected")
	}
}
func TestLiveOAuthFirstSteps(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" {
		t.Skip("verified local engine required")
	}
	d := t.TempDir()
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 35*time.Second)
	defer c()
	defer e.Close(ctx)
	for _, kind := range []string{"onedrive", "drive", "dropbox"} {
		f, err := newOAuthFlow(ctx, e, kind, nil)
		if err != nil {
			t.Fatal(err)
		}
		q, err := f.Step(ctx, nil, "", nil)
		if err != nil || q.State == "" || q.Option == nil {
			t.Fatal("first question", err)
		}
		if kind == "drive" {
			if q.Option.Name != "config_shared_client_id" {
				t.Fatal("unexpected google question")
			}
			next, err := f.Step(ctx, &q, "false", nil)
			if err != nil || next.Option == nil || next.Option.Name != "client_id" {
				t.Fatal("custom client question", err)
			}
		} else if q.Option.Name != "config_is_local" {
			t.Fatal("unexpected first browser question")
		}
		if err = f.Cancel(); err != nil {
			t.Fatal("cancel cleanup", err)
		}
		rs, err := e.Remotes(ctx)
		if err != nil || len(rs) != 0 {
			t.Fatal("temporary remote remains", err)
		}
		if _, ok := interruptedOAuth(e); ok {
			t.Fatal("marker remains")
		}
	}
	t.Log("Actual pinned rclone OAuth first questions for OneDrive/Google/Dropbox; Google custom OAuth requirement; cancellation deletes temporary remotes without browser login")
}

type oauthMock struct {
	calls int
	url   string
}

func (m *oauthMock) Call(_ context.Context, method string, _ map[string]any, out any) error {
	var jsonString string
	switch method {
	case "config/update":
		jsonString = `{"jobid":7}`
	case "job/status":
		m.calls++
		if m.calls == 1 {
			jsonString = `{"finished":false}`
		} else {
			jsonString = `{"finished":true,"success":true,"output":{"State":"","Option":null,"Error":""}}`
		}
	case "config/oauthstatus":
		jsonString = `{"status":"running","authUrl":"` + m.url + `"}`
	default:
		return nil
	}
	return json.Unmarshal([]byte(jsonString), out)
}
func TestOAuthAsyncCallback(t *testing.T) {
	m := &oauthMock{url: "http://127.0.0.1:53682/auth?state=fixture"}
	f := OAuthFlow{rc: m, Name: "OneDrive-fixture", Kind: "onedrive", Params: map[string]string{}}
	prior := OAuthQuestion{State: "pending", Option: &OAuthOption{Name: "config_is_local", Type: "bool", Examples: []OAuthExample{{Value: "true"}}}}
	ctx, c := context.WithTimeout(context.Background(), 4*time.Second)
	defer c()
	opened := 0
	q, e := f.Step(ctx, &prior, "true", func(raw string) {
		if !strings.Contains(raw, "fixture") {
			t.Fatal("wrong callback")
		}
		opened++
	})
	if e != nil || q.State != "" || opened != 1 || f.job != 0 {
		t.Fatal("async completion failed", e, opened)
	}
}

// Exercise the actual official local OAuth callback listener, then abandon the
// flow. Do not open its URL, sign in, or authorize any external account.
func TestLiveOAuthBrowserCancel(t *testing.T) {
	bin := os.Getenv("CLOUDMOUNT_RCLONE_TEST")
	if bin == "" || os.Getenv("CLOUDMOUNT_OAUTH_CANCEL_TEST") != "YES" {
		t.Skip("explicit opt-in to isolated official OAuth callback start/cancel")
	}
	d := t.TempDir()
	e := NewEngine(bin, filepath.Join(d, "rclone.conf"), filepath.Join(d, "cache"))
	ctx, c := context.WithTimeout(context.Background(), 30*time.Second)
	defer c()
	defer e.Close(ctx)
	f, err := newOAuthFlow(ctx, e, "onedrive", nil)
	if err != nil {
		t.Fatal(err)
	}
	q, err := f.Step(ctx, nil, "", nil)
	if err != nil || q.Option == nil || q.Option.Name != "config_is_local" {
		t.Fatal("first question", err)
	}
	step, abort := context.WithTimeout(ctx, 12*time.Second)
	opened := false
	_, err = f.Step(step, &q, "true", func(raw string) {
		if validCallback(raw) {
			opened = true
			abort()
		}
	})
	abort()
	if !opened || err == nil {
		t.Fatal("actual local authorization callback not observed/cancelled", err)
	}
	if err = f.Cancel(); err != nil {
		t.Fatal("cancel cleanup", err)
	}
	rs, err := e.Remotes(ctx)
	if err != nil || len(rs) != 0 {
		t.Fatal("temporary remote remains")
	}
	t.Log("Official actual OAuth local callback listener observed, cancelled, and provisional configuration cleaned; no account was authorized")
}
