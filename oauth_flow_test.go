package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	q, e := f.Step(ctx, &prior, "true", func(raw string) error {
		if !strings.Contains(raw, "fixture") {
			t.Fatal("wrong callback")
		}
		opened++
		return nil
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
	_, err = f.Step(step, &q, "true", func(raw string) error {
		if validCallback(raw) {
			opened = true
			abort()
		}
		return nil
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

// Full post-browser OneDrive state sequence; opaque state/drive IDs pass intact.
type oneDriveSequence struct {
	step      int
	errorMode string
	answer    string
}

func (m *oneDriveSequence) Call(_ context.Context, method string, in map[string]any, out any) error {
	var value string
	switch method {
	case "config/create", "config/update":
		if method == "config/update" {
			opts := in["opt"].(map[string]any)
			if opts["continue"] != true || opts["state"] != []string{"", "oauth*state", "choose_type_done", "driveid_final", "driveid_final_end"}[m.step] || opts["result"] != []string{"", "true", "onedrive", "id-2", "true"}[m.step] {
				return fmt.Errorf("state or answer mismatch")
			}
		}
		m.step++
		value = `{"jobid":7}`
	case "job/status":
		questions := []string{
			`{"State":"oauth*state","Option":{"Name":"config_is_local","Type":"bool","Examples":[{"Value":"true"}]}}`,
			`{"State":"choose_type_done","Option":{"Name":"config_type","Type":"string","Examples":[{"Value":"onedrive"},{"Value":"sharepoint"}],"Exclusive":true}}`,
			`{"State":"driveid_final","Option":{"Name":"config_driveid","Type":"string","Examples":[{"Value":"id-1","Help":"OneDrive"},{"Value":"id-2","Help":"OneDrive"}],"Default":"id-2"}}`,
			`{"State":"driveid_final_end","Option":{"Name":"config_drive_ok","Type":"bool","Examples":[{"Value":"true"},{"Value":"false"}],"Default":true}}`,
			`{"State":"","Option":null,"Error":""}`,
		}
		if m.errorMode == "job" && m.step == 2 {
			value = `{"finished":true,"success":false,"error":"invalid_grant AADSTS50076 user@example.org oauth-token-fixture"}`
		} else if m.errorMode == "graph" && m.step == 3 {
			value = `{"finished":true,"success":true,"output":{"State":"driveid","Error":"Failed to query available drives: 403 https://private.example/secret?access_token=oauth-token-fixture","Option":{"Name":"config_driveid_fixed","Required":true}}}`
		} else {
			value = `{"finished":true,"success":true,"output":` + questions[m.step-1] + `}`
		}
	default:
		return nil
	}
	return json.Unmarshal([]byte(value), out)
}
func TestOneDrivePostBrowserSequence(t *testing.T) {
	for _, mode := range []string{"", "job", "graph"} {
		t.Run(mode, func(t *testing.T) {
			f := OAuthFlow{rc: &oneDriveSequence{errorMode: mode}, Name: "OneDrive-fixture", Kind: "onedrive", Params: map[string]string{}}
			ctx, c := context.WithTimeout(context.Background(), 5*time.Second)
			defer c()
			var prior *OAuthQuestion
			for i, a := range []string{"", "true", "onedrive", "id-2", "true"} {
				q, e := f.Step(ctx, prior, a, nil)
				if (mode == "job" && i == 1) || (mode == "graph" && i == 2) {
					if e == nil || strings.Contains(e.Error(), "oauth-token-fixture") || strings.Contains(e.Error(), "private.example") || strings.Contains(e.Error(), "user@example.org") {
						t.Fatalf("missing sanitized error")
					}
					if mode == "job" && (!strings.Contains(e.Error(), "网页登录及令牌交换") || !strings.Contains(e.Error(), "额外身份验证")) {
						t.Fatal(e)
					}
					if mode == "graph" && (!strings.Contains(e.Error(), "查询授权磁盘") || !strings.Contains(e.Error(), "拒绝授权") || q.Option == nil) {
						t.Fatal(e)
					}
					return
				}
				if e != nil {
					t.Fatal(e)
				}
				prior = &q
			}
			if mode != "" || prior.State != "" || f.job != 0 {
				t.Fatal("flow not terminal")
			}
		})
	}
}
func TestOAuthDiagnosticsPrivacy(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{"x509 certificate private token=secret-fixture", "TLS"},
		{"dial tcp internal.host:443", "DNS"},
		{"context deadline exceeded", "超时"},
		{"AADSTS65001 tenant.example", "管理员"},
		{"AADSTS50011 location=https://private", "回调"},
		{"429 token=secret-fixture", "限流"},
		{"No drives found", "未找到"},
		{"unexpected private.example token=secret-fixture", "未知错误"},
	} {
		got := oauthDiagnostic("fixture", c.raw, "未知错误").Error()
		if !strings.Contains(got, c.want) || strings.Contains(got, "secret-fixture") || strings.Contains(got, "private.example") || strings.Contains(got, "internal.host") {
			t.Fatal(got)
		}
	}
}
