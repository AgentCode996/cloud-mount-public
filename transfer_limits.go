package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type TransferLimits struct {
	Parallel    int `json:"parallel_files"`
	UploadKiB   int `json:"upload_kib_s"`
	DownloadKiB int `json:"download_kib_s"`
	APIRequests int `json:"api_requests_s"`
}

func defaultLimits() TransferLimits { return TransferLimits{1, 2048, 4096, 2} }
func validateLimits(l TransferLimits) error {
	if l.Parallel < 1 || l.Parallel > 4 || l.UploadKiB < 128 || l.UploadKiB > 102400 || l.DownloadKiB < 128 || l.DownloadKiB > 102400 || l.APIRequests < 1 || l.APIRequests > 5 {
		return errors.New("并发文件数 1–4；上传/下载 128–102400 KiB/s；API 1–5 次/秒。")
	}
	return nil
}
func (l TransferLimits) effective() TransferLimits {
	if validateLimits(l) != nil {
		return defaultLimits()
	}
	return l
}

// One daemon plus at most one transfer subprocess share the configured budget.
// The half-share cap is deliberately conservative when only one is active.
func (l TransferLimits) args() []string {
	l = l.effective()
	return []string{"--transfers", strconv.Itoa(l.Parallel), "--checkers", "1", "--multi-thread-streams", "1", "--bwlimit", fmt.Sprintf("%dk:%dk", l.UploadKiB/2, l.DownloadKiB/2), "--tpslimit", fmt.Sprintf("%.1f", float64(l.APIRequests)/2), "--tpslimit-burst", "1", "--retries", "1", "--low-level-retries", "1"}
}
func (e *Engine) transferArgs(args []string) []string {
	e.mu.Lock()
	l := e.Limits
	e.mu.Unlock()
	return append(args, l.args()...)
}

// Honors explicit Retry-After or bounded exponential delay with jitter. A
// requested wait longer than five minutes is never shortened: stop and surface
// the limit rather than sending earlier.
func retryAfter(raw string, attempt int, now time.Time) (time.Duration, bool) {
	if attempt < 0 || attempt > 2 {
		return 0, false
	}
	base := time.Second*time.Duration(1<<attempt) + time.Duration(rand.IntN(350))*time.Millisecond
	if raw != "" {
		var d time.Duration
		if n, e := strconv.Atoi(strings.TrimSpace(raw)); e == nil && n >= 0 && n <= 86400 {
			d = time.Duration(n) * time.Second
		} else if at, e := http.ParseTime(raw); e == nil {
			d = at.Sub(now)
		} else {
			return 0, false
		}
		if d > 5*time.Minute {
			return 0, false
		}
		if d > base {
			base = d
		}
	}
	return base, true
}
func waitRetry(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Read-only HTTP request helper. Never blindly retries mutations or login.
func readWithBackoff(ctx context.Context, c *http.Client, makeReq func() (*http.Request, error)) (*http.Response, error) {
	for a := 0; a < 3; a++ {
		req, e := makeReq()
		if e != nil {
			return nil, e
		}
		if req.Method != "GET" && req.Method != "PROPFIND" {
			return nil, errors.New("仅重试只读请求")
		}
		res, e := c.Do(req)
		if e != nil {
			return nil, e
		}
		if res.StatusCode != 429 && res.StatusCode != 503 {
			return res, nil
		}
		d, ok := retryAfter(res.Header.Get("Retry-After"), a, time.Now())
		if !ok || a == 2 {
			return res, nil
		}
		res.Body.Close()
		if e = waitRetry(ctx, d); e != nil {
			return nil, e
		}
	}
	return nil, errors.New("已达到重试上限")
}

const rateLimitedMessage = "服务商返回限流。任务已停止，不会盲目重试；请遵守官方等待时间后手动重试。"

func indicatesThrottle(raw string) bool {
	s := strings.ToLower(raw)
	return strings.Contains(s, "too many requests") || strings.Contains(s, "throttl") || strings.Contains(s, "http 429") || strings.Contains(s, "429 too") || strings.Contains(s, "status code 429") || strings.Contains(s, "status 429")
}
func safeTransferError(err error, fallback string) error {
	var rc *rcFailure
	if errors.As(err, &rc) && rc.category != nil && strings.Contains(rc.category.Error(), "限流") {
		return errors.New(rateLimitedMessage)
	}
	if err != nil && (strings.Contains(err.Error(), "服务商返回限流") || indicatesThrottle(err.Error())) {
		return errors.New(rateLimitedMessage)
	}
	return errors.New(fallback)
}

type throttleSink struct{ limited bool }

func (s *throttleSink) Write(b []byte) (int, error) {
	if indicatesThrottle(string(b)) {
		s.limited = true
	}
	return len(b), nil
}
