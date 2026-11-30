package telegram

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ta "github.com/mymmrac/telego/telegoapi"
	"github.com/stretchr/testify/require"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/channels"
	"github.com/sipeed/picoclaw/pkg/config"
)

func TestSendChunkDoesNotRetryUnrelatedFailuresAsPlainText(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		kind error
	}{
		{"rate_limit", &ta.Error{ErrorCode: 429, Description: "Too Many Requests", Parameters: &ta.ResponseParameters{RetryAfter: 3600}}, channels.ErrRateLimit},
		{"forbidden", &ta.Error{ErrorCode: 403, Description: "Forbidden: bot was blocked by the user"}, channels.ErrSendFailed},
		{"transport", errors.New("connection reset by peer"), channels.ErrTemporary},
	} {
		t.Run(test.name, func(t *testing.T) {
			caller := &stubCaller{callFn: func(context.Context, string, *ta.RequestData) (*ta.Response, error) {
				return nil, test.err
			}}
			ch := newTestChannel(t, caller)
			_, err := ch.sendChunk(
				context.Background(),
				sendChunkParams{chatID: 1, content: "hello", mdFallback: "hello"},
			)
			require.Error(t, err)
			require.ErrorIs(t, err, test.err)
			require.ErrorIs(t, err, test.kind)
			require.Len(t, caller.calls, 1, "only parse errors may trigger a plain-text fallback")
		})
	}
}

func TestFloodControlCaller_SharesCooldownAndKeepsPollingAvailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		calls := 0
		underlying := &stubCaller{callFn: func(context.Context, string, *ta.RequestData) (*ta.Response, error) {
			calls++
			if calls == 1 {
				return &ta.Response{Error: &ta.Error{
					ErrorCode:   429,
					Description: "Too Many Requests",
					Parameters:  &ta.ResponseParameters{RetryAfter: 3600},
				}}, nil
			}
			return &ta.Response{Ok: true}, nil
		}}
		caller := &floodControlCaller{caller: underlying}
		call := func(method string) error {
			_, err := caller.Call(context.Background(), "https://telegram.invalid/bot-test/"+method, &ta.RequestData{})
			return err
		}
		err := call("sendMessage")
		require.ErrorIs(t, err, channels.ErrRateLimit)
		var retryAfter channels.RetryAfterError
		require.ErrorAs(t, err, &retryAfter)
		require.Equal(t, time.Hour, retryAfter.RetryAfter())
		for _, method := range []string{"editMessageText", "sendMessageDraft", "sendPhoto", "sendChatAction", "deleteMessage", "setMyCommands"} {
			require.ErrorIs(t, call(method), channels.ErrRateLimit)
		}
		require.Equal(t, 1, calls, "other producers must not call Telegram during the cooldown")
		require.NoError(t, call("getUpdates"))
		require.Equal(t, 2, calls, "receiving updates must remain possible")
		time.Sleep(time.Hour - time.Second)
		require.ErrorIs(t, call("sendMessage"), channels.ErrRateLimit)
		require.Equal(t, 2, calls)
		time.Sleep(time.Second)
		require.NoError(t, call("sendMessage"))
		require.Equal(t, 3, calls)
	})
}

func TestFloodControlCaller_ConcurrentProducersDoNotBypassCooldown(t *testing.T) {
	underlying := &stubCaller{callFn: func(context.Context, string, *ta.RequestData) (*ta.Response, error) {
		return nil, &ta.Error{ErrorCode: 429, Parameters: &ta.ResponseParameters{RetryAfter: 3600}}
	}}
	caller := &floodControlCaller{caller: underlying}
	_, err := caller.Call(context.Background(), "https://telegram.invalid/sendMessage", &ta.RequestData{})
	require.ErrorIs(t, err, channels.ErrRateLimit)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			_, callErr := caller.Call(
				context.Background(),
				"https://telegram.invalid/editMessageText",
				&ta.RequestData{},
			)
			if !errors.Is(callErr, channels.ErrRateLimit) {
				t.Errorf("concurrent producer bypassed cooldown: %v", callErr)
			}
		})
	}
	wg.Wait()
	require.Len(t, underlying.calls, 1)
}

func TestFloodControlCaller_DoesNotShortenAnExistingDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, release := make(chan struct{}), make(chan struct{})
		finished := make(chan error, 1)
		caller := &floodControlCaller{
			caller: &stubCaller{callFn: func(context.Context, string, *ta.RequestData) (*ta.Response, error) {
				close(entered)
				<-release
				return nil, &ta.Error{ErrorCode: 429, Parameters: &ta.ResponseParameters{RetryAfter: 1}}
			}},
		}
		go func() {
			_, err := caller.Call(context.Background(), "https://telegram.invalid/sendMessage", &ta.RequestData{})
			finished <- err
		}()
		<-entered
		caller.mu.Lock()
		caller.until = time.Now().Add(time.Hour)
		caller.cause = &ta.Error{ErrorCode: 429, Parameters: &ta.ResponseParameters{RetryAfter: 3600}}
		caller.mu.Unlock()
		close(release)
		var retryAfter channels.RetryAfterError
		require.ErrorAs(t, <-finished, &retryAfter)
		require.Equal(t, time.Hour, retryAfter.RetryAfter())
	})
}

func TestFloodControlCaller_PreservesContextCancellation(t *testing.T) {
	caller := &floodControlCaller{
		caller: &stubCaller{callFn: func(context.Context, string, *ta.RequestData) (*ta.Response, error) {
			t.Fatal("canceled requests must not reach the API")
			return nil, nil
		}},
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := caller.Call(ctx, "https://telegram.invalid/sendMessage", &ta.RequestData{})
	require.ErrorIs(t, err, context.Canceled)
}

func TestNewTelegramChannel_WiresSharedFloodControl(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		name := "direct"
		if proxy {
			name = "proxy"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
					t.Errorf("unexpected API method: %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write(
					[]byte(
						`{"ok":false,"error_code":429,"description":"Too Many Requests","parameters":{"retry_after":3600}}`,
					),
				)
			}))
			defer server.Close()
			t.Setenv("HTTP_PROXY", "")
			t.Setenv("HTTPS_PROXY", "")
			cfg := &config.TelegramSettings{BaseURL: server.URL, Token: *config.NewSecureString(testToken)}
			if proxy {
				cfg.BaseURL, cfg.Proxy = "http://telegram.invalid", server.URL
			}
			ch, err := NewTelegramChannel(&config.Channel{Type: config.ChannelTelegram, Enabled: true}, cfg, nil)
			require.NoError(t, err)
			ch.SetRunning(true)
			for range 2 {
				_, err = ch.Send(context.Background(), bus.OutboundMessage{ChatID: "1", Content: "hello"})
				require.ErrorIs(t, err, channels.ErrRateLimit)
			}
			require.Equal(t, int32(1), calls.Load(), "the second send must be rejected locally")
		})
	}
}
