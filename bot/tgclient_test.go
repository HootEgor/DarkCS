package bot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPollErrorHandler(t *testing.T) {
	const token = "1234567890:AAFakeTokenForTests_0123456789abcde"
	pollErr := fmt.Errorf("failed to execute POST request to getUpdates: %w", &url.Error{
		Op:  "Post",
		URL: "https://api.telegram.org/bot" + token + "/getUpdates",
		Err: context.DeadlineExceeded,
	})

	tests := []struct {
		name      string
		interval  time.Duration
		calls     int
		wantLines int
	}{
		{name: "single error is logged", interval: time.Hour, calls: 1, wantLines: 1},
		{name: "repeats within interval are suppressed", interval: time.Hour, calls: 5, wantLines: 1},
		{name: "zero interval logs every error", interval: 0, calls: 3, wantLines: 3},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			handle := pollErrorHandler(slog.New(slog.NewTextHandler(&buf, nil)), tt.interval, 0, func() {}, time.Now)
			for range tt.calls {
				handle(pollErr)
			}
			out := buf.String()
			if strings.Contains(out, token) || strings.Contains(out, "AAFakeToken") {
				t.Fatalf("token leaked into log: %s", out)
			}
			if !strings.Contains(out, "context deadline exceeded") {
				t.Errorf("cause missing from log: %s", out)
			}
			if got := strings.Count(out, "get updates"); got != tt.wantLines {
				t.Errorf("logged %d lines, want %d:\n%s", got, tt.wantLines, out)
			}
		})
	}
}

func TestPollErrorHandlerRecreate(t *testing.T) {
	tests := []struct {
		name       string
		gaps       []time.Duration // gap before each error after the first
		wantResets []int           // 1-based error numbers that trigger a reset
		wantLogs   int             // reset log lines, at most one per minute
	}{
		{name: "two errors do not reset", gaps: []time.Duration{11 * time.Second}},
		{name: "third consecutive error resets", gaps: []time.Duration{11 * time.Second, 11 * time.Second}, wantResets: []int{3}, wantLogs: 1},
		{name: "streak restarts after reset", gaps: repeat(11*time.Second, 6), wantResets: []int{3, 6}, wantLogs: 1},
		{name: "reset log is limited to once per minute", gaps: repeat(11*time.Second, 11), wantResets: []int{3, 6, 9, 12}, wantLogs: 2},
		{name: "long gap restarts streak", gaps: []time.Duration{11 * time.Second, 31 * time.Second, 11 * time.Second, 11 * time.Second}, wantResets: []int{5}, wantLogs: 1},
		{name: "gap of exactly 30s restarts streak", gaps: []time.Duration{streakGap, streakGap}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			clock := time.Date(2026, 11, 20, 16, 47, 0, 0, time.UTC)
			n := 0
			var resets []int
			handle := pollErrorHandler(slog.New(slog.NewTextHandler(&buf, nil)), time.Minute, 0,
				func() { resets = append(resets, n) },
				func() time.Time { return clock })

			n = 1
			handle(context.DeadlineExceeded)
			for _, gap := range tt.gaps {
				clock = clock.Add(gap)
				n++
				handle(context.DeadlineExceeded)
			}

			if fmt.Sprint(resets) != fmt.Sprint(tt.wantResets) {
				t.Errorf("resets on errors %v, want %v", resets, tt.wantResets)
			}
			if got := strings.Count(buf.String(), "recreate telegram transport"); got != tt.wantLogs {
				t.Errorf("logged %d recreate lines, want %d", got, tt.wantLogs)
			}
		})
	}
}

func repeat(d time.Duration, n int) []time.Duration {
	s := make([]time.Duration, n)
	for i := range s {
		s[i] = d
	}
	return s
}

func TestSwitchTransport(t *testing.T) {
	tests := []struct {
		name      string
		recreate  bool
		wantConns int32
	}{
		{name: "after a timeout the next request reuses the connection", wantConns: 1},
		{name: "recreate dials a new connection", recreate: true, wantConns: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/hang" {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			var conns atomic.Int32
			srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
				if s == http.StateNew {
					conns.Add(1)
				}
			}
			srv.EnableHTTP2 = true
			srv.StartTLS()
			defer srv.Close()

			tlsCfg := srv.Client().Transport.(*http.Transport).TLSClientConfig
			st := newSwitchTransport(func() *http.Transport {
				tr := newTelegramTransport()
				tr.TLSClientConfig = tlsCfg.Clone()
				return tr
			})
			client := &http.Client{Transport: st}

			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/hang", nil)
			start := time.Now()
			_, err := client.Do(req)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("hung request: err = %v, want deadline exceeded", err)
			}
			if d := time.Since(start); d > 2*time.Second {
				t.Fatalf("hung request returned after %s, want ~200ms", d)
			}

			if tt.recreate {
				st.recreate()
			}
			resp, err := client.Get(srv.URL + "/ok")
			if err != nil {
				t.Fatalf("request after timeout: %v", err)
			}
			resp.Body.Close()
			if resp.ProtoMajor != 2 {
				t.Errorf("proto = %s, want HTTP/2", resp.Proto)
			}
			if got := conns.Load(); got != tt.wantConns {
				t.Errorf("server saw %d connections, want %d", got, tt.wantConns)
			}
		})
	}
}
