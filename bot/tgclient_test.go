package bot

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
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
			handle := pollErrorHandler(slog.New(slog.NewTextHandler(&buf, nil)), tt.interval, 0)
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
