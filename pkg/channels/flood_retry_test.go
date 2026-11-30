package channels

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/time/rate"

	"github.com/sipeed/picoclaw/pkg/bus"
)

type testRetryAfterError struct{ delay time.Duration }

func (e *testRetryAfterError) Error() string             { return "flood control" }
func (e *testRetryAfterError) Is(target error) bool      { return target == ErrRateLimit }
func (e *testRetryAfterError) RetryAfter() time.Duration { return e.delay }

func TestSendWithRetry_HonorsPlatformDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestManager()
		calls := 0
		ch := &mockChannel{sendFn: func(context.Context, bus.OutboundMessage) error {
			calls++
			if calls == 1 {
				return fmt.Errorf("wrapped: %w", &testRetryAfterError{delay: time.Hour})
			}
			return nil
		}}
		w := &channelWorker{ch: ch, limiter: rate.NewLimiter(rate.Inf, 1)}
		start := time.Now()
		_, err := m.sendWithRetry(context.Background(), "test", w, testOutboundMessage(bus.OutboundMessage{
			Channel: "test", ChatID: "chat", Content: "reply",
		}))
		if err != nil || calls != 2 || time.Since(start) != time.Hour {
			t.Fatalf("retry result: err=%v calls=%d elapsed=%v", err, calls, time.Since(start))
		}
	})
}

func TestSendWithRetry_CanCancelLongPlatformDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestManager()
		calls := 0
		ch := &mockChannel{sendFn: func(context.Context, bus.OutboundMessage) error {
			calls++
			return &testRetryAfterError{delay: 14 * time.Hour}
		}}
		w := &channelWorker{ch: ch, limiter: rate.NewLimiter(rate.Inf, 1)}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_, err := m.sendWithRetry(ctx, "test", w, testOutboundMessage(bus.OutboundMessage{
			Channel: "test", ChatID: "chat", Content: "reply",
		}))
		if !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
			t.Fatalf("canceled retry: err=%v calls=%d", err, calls)
		}
	})
}

func TestSendMediaWithRetry_HonorsPlatformDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newTestManager()
		calls := 0
		ch := &mockMediaChannel{sendMediaFn: func(context.Context, bus.OutboundMediaMessage) ([]string, error) {
			calls++
			if calls == 1 {
				return nil, &testRetryAfterError{delay: time.Hour}
			}
			return []string{"message"}, nil
		}}
		w := &channelWorker{ch: ch, limiter: rate.NewLimiter(rate.Inf, 1)}
		start := time.Now()
		_, err := m.sendMediaWithRetry(
			context.Background(),
			"test",
			w,
			testOutboundMediaMessage(bus.OutboundMediaMessage{
				Channel: "test", ChatID: "chat",
			}),
		)
		if err != nil || calls != 2 || time.Since(start) != time.Hour {
			t.Fatalf("media retry result: err=%v calls=%d elapsed=%v", err, calls, time.Since(start))
		}
	})
}

type shortMessageChannel struct{ mockChannel }

func (*shortMessageChannel) MaxMessageLength() int { return 5 }

func TestSendMessage_ReportsFailureAndStopsRemainingChunks(t *testing.T) {
	m := newTestManager()
	calls := 0
	ch := &shortMessageChannel{mockChannel: mockChannel{sendFn: func(context.Context, bus.OutboundMessage) error {
		calls++
		return ErrSendFailed
	}}}
	m.channels["test"] = ch
	m.workers["test"] = &channelWorker{ch: ch, limiter: rate.NewLimiter(rate.Inf, 1)}
	err := m.SendMessage(context.Background(), testOutboundMessage(bus.OutboundMessage{
		Channel: "test", ChatID: "chat", Content: "first second third",
	}))
	if !errors.Is(err, ErrSendFailed) || calls != 1 {
		t.Fatalf("delivery failure was hidden or later chunks were sent: err=%v calls=%d", err, calls)
	}
}
