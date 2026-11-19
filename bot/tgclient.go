package bot

import (
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"DarkCS/internal/lib/sl"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
)

// newTelegramAPI creates a gotgbot client on an HTTP client that health-checks idle
// HTTP/2 connections: a timed-out long poll cancels its stream but leaves a dead
// connection in the pool otherwise, and getUpdates then fails for 30-45 minutes.
func newTelegramAPI(token string) (*tgbotapi.Bot, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.HTTP2 = &http.HTTP2Config{
		SendPingTimeout: 30 * time.Second,
		PingTimeout:     10 * time.Second,
	}
	api, err := tgbotapi.NewBot(token, &tgbotapi.BotOpts{
		BotClient: &tgbotapi.BaseBotClient{Client: http.Client{Transport: tr}},
	})
	if err != nil {
		return nil, fmt.Errorf("creating api instance: %s", sl.Redact(err.Error()))
	}
	return api, nil
}

// newUpdater replaces gotgbot's default error output, which prints the request URL with
// the bot token to stderr, with redacted logging.
func newUpdater(dispatcher *ext.Dispatcher, log *slog.Logger) *ext.Updater {
	return ext.NewUpdater(dispatcher, &ext.UpdaterOpts{
		UnhandledErrFunc: pollErrorHandler(log, time.Minute, time.Second),
	})
}

func newDispatcher(log *slog.Logger) *ext.Dispatcher {
	return ext.NewDispatcher(&ext.DispatcherOpts{
		Error: func(_ *tgbotapi.Bot, _ *ext.Context, err error) ext.DispatcherAction {
			log.Warn("handling update", redactedErr(err))
			return ext.DispatcherActionNoop
		},
		MaxRoutines: ext.DefaultMaxRoutines,
	})
}

// pollErrorHandler logs failed getUpdates calls at most once per interval, since the
// logger may forward to the admin chat and a stall repeats the error every ~11 s. The
// pause replaces the one gotgbot makes only when no handler is set. Polling runs in one
// goroutine, so the state needs no lock.
func pollErrorHandler(log *slog.Logger, interval, pause time.Duration) func(error) {
	var last time.Time
	suppressed := 0
	return func(err error) {
		if time.Since(last) >= interval {
			log.Warn("get updates", redactedErr(err), slog.Int("suppressed", suppressed))
			last = time.Now()
			suppressed = 0
		} else {
			suppressed++
		}
		time.Sleep(pause)
	}
}

func redactedErr(err error) slog.Attr {
	return slog.String("error", sl.Redact(err.Error()))
}
