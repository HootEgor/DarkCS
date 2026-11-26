package bot

import (
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"DarkCS/internal/lib/sl"

	tgbotapi "github.com/PaulSonOfLars/gotgbot/v2"
	"github.com/PaulSonOfLars/gotgbot/v2/ext"
)

// newTelegramAPI creates a gotgbot client whose HTTP transport can be swapped for a
// fresh one. The returned recreate replaces the transport: Telegram can keep a live
// HTTP/2 connection that answers pings but never answers getUpdates, and closing only
// idle connections did not drop it (T61a70935).
func newTelegramAPI(token string) (*tgbotapi.Bot, func(), error) {
	st := newSwitchTransport(newTelegramTransport)
	api, err := tgbotapi.NewBot(token, &tgbotapi.BotOpts{
		BotClient: &tgbotapi.BaseBotClient{Client: http.Client{Transport: st}},
	})
	if err != nil {
		return nil, nil, fmt.Errorf("creating api instance: %s", sl.Redact(err.Error()))
	}
	return api, st.recreate, nil
}

// newTelegramTransport returns a transport that health-checks idle HTTP/2 connections:
// a timed-out long poll cancels its stream but can leave a dead connection in the pool.
func newTelegramTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.HTTP2 = &http.HTTP2Config{
		SendPingTimeout: 30 * time.Second,
		PingTimeout:     10 * time.Second,
	}
	return tr
}

// switchTransport is a RoundTripper whose underlying transport can be replaced while
// requests are in flight. gotgbot keeps http.Client by value inside BaseBotClient, so
// swapping the transport behind it is the only race-free way to get new connections
// without rebuilding the Bot, the updater and every messenger holding the Bot.
type switchTransport struct {
	cur   atomic.Pointer[http.Transport]
	newTr func() *http.Transport
}

func newSwitchTransport(newTr func() *http.Transport) *switchTransport {
	st := &switchTransport{newTr: newTr}
	st.cur.Store(newTr())
	return st
}

// RoundTrip sends the request through the current transport.
func (st *switchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return st.cur.Load().RoundTrip(req)
}

// recreate routes new requests through a fresh transport and closes the old one's idle
// connections. Requests still running on the old transport end by their own context
// deadline; their connections then go idle and close by IdleConnTimeout.
func (st *switchTransport) recreate() {
	st.cur.Swap(st.newTr()).CloseIdleConnections()
}

// newUpdater replaces gotgbot's default error output, which prints the request URL with
// the bot token to stderr, with redacted logging.
func newUpdater(dispatcher *ext.Dispatcher, log *slog.Logger, recreate func()) *ext.Updater {
	return ext.NewUpdater(dispatcher, &ext.UpdaterOpts{
		UnhandledErrFunc: pollErrorHandler(log, time.Minute, time.Second, recreate, time.Now),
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

const (
	// recreateStreak is the number of consecutive getUpdates errors that recreates the transport.
	recreateStreak = 3
	// streakGap is the longest gap between errors that still continues a streak.
	streakGap = 30 * time.Second
)

// pollErrorHandler logs failed getUpdates calls at most once per interval, since the
// logger may forward to the admin chat and a stall repeats the error every ~11 s. The
// pause replaces the one gotgbot makes only when no handler is set. Every
// recreateStreak-th consecutive error calls recreate, logged like the errors at most once
// per interval. A hung getUpdates is already aborted by its request context
// (RequestOpts.Timeout), so the handler only has to move polling to new connections.
// Polling runs in one goroutine, so the state needs no lock.
func pollErrorHandler(log *slog.Logger, interval, pause time.Duration, recreate func(), now func() time.Time) func(error) {
	var last, lastErr, lastRecreate time.Time
	suppressed, streak, recreates := 0, 0, 0
	return func(err error) {
		t := now()
		if t.Sub(last) >= interval {
			log.Warn("get updates", redactedErr(err), slog.Int("suppressed", suppressed))
			last = t
			suppressed = 0
		} else {
			suppressed++
		}
		if !lastErr.IsZero() && t.Sub(lastErr) < streakGap {
			streak++
		} else {
			streak = 1
		}
		lastErr = t
		if streak >= recreateStreak {
			recreate()
			streak = 0
			recreates++
			if t.Sub(lastRecreate) >= interval {
				log.Warn("recreate telegram transport", slog.Int("recreates", recreates))
				lastRecreate = t
				recreates = 0
			}
		}
		time.Sleep(pause)
	}
}

func redactedErr(err error) slog.Attr {
	return slog.String("error", sl.Redact(err.Error()))
}
