package channels

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"

	"github.com/sipeed/picoclaw/pkg/bus"
)

// startRetireTestWorker registers ch in m and runs its worker goroutines with
// an unlimited rate limiter so sends never wait on throttling.
func startRetireTestWorker(m *Manager, name string, ch Channel) (*channelWorker, context.CancelFunc) {
	w := newChannelWorker(name, ch, name)
	w.limiter = rate.NewLimiter(rate.Inf, 1)
	m.channels[name] = ch
	m.workers[name] = w
	ctx, cancel := context.WithCancel(context.Background())
	go m.runWorker(ctx, name, w)
	go m.runMediaWorker(ctx, name, w)
	return w, cancel
}

// fillQueueBehindBlockedWorker occupies the worker inside Send and fills w.queue
// to capacity so the next enqueue blocks on the full queue.
func fillQueueBehindBlockedWorker(
	t *testing.T,
	w *channelWorker,
	channelName string,
	started <-chan struct{},
) {
	t.Helper()

	w.queue <- testOutboundMessage(bus.OutboundMessage{
		Channel: channelName,
		ChatID:  "chat-1",
		Content: "inflight",
	})
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("worker did not start sending the in-flight message")
	}
	for i := range cap(w.queue) {
		w.queue <- testOutboundMessage(bus.OutboundMessage{
			Channel: channelName,
			ChatID:  "chat-1",
			Content: fmt.Sprintf("queued-%d", i),
		})
	}
}

func TestSendToChannelBlockedDuringWorkerRetirement(t *testing.T) {
	shutdowns := []struct {
		name string
		stop func(*Manager)
	}{
		{name: "UnregisterChannel", stop: func(m *Manager) { m.UnregisterChannel("test") }},
		{name: "StopAll", stop: func(m *Manager) { _ = m.StopAll(context.Background()) }},
	}

	for _, tc := range shutdowns {
		t.Run(tc.name, func(t *testing.T) {
			for iter := range 5 {
				m := newTestManager()
				started := make(chan struct{}, 1)
				release := make(chan struct{})
				var releaseOnce sync.Once
				releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
				defer releaseWorker()

				ch := &mockChannel{
					sendFn: func(_ context.Context, _ bus.OutboundMessage) error {
						select {
						case started <- struct{}{}:
						default:
						}
						<-release
						return nil
					},
				}
				w, cancel := startRetireTestWorker(m, "test", ch)
				defer cancel()

				fillQueueBehindBlockedWorker(t, w, "test", started)

				sendErr := make(chan error, 1)
				go func() {
					sendErr <- m.SendToChannel(context.Background(), "test", "chat-1", "raced")
				}()
				// Let SendToChannel resolve the worker and block on the full queue.
				time.Sleep(50 * time.Millisecond)

				stopped := make(chan struct{})
				go func() {
					tc.stop(m)
					close(stopped)
				}()

				select {
				case err := <-sendErr:
					if err == nil {
						t.Fatalf("iteration %d: SendToChannel() = nil, want error for retired worker", iter)
					}
					if !strings.Contains(err.Error(), "retired") {
						t.Fatalf("iteration %d: SendToChannel() error = %q, want retired worker error", iter, err)
					}
				case <-time.After(2 * time.Second):
					t.Fatalf("iteration %d: SendToChannel() did not return after worker retirement", iter)
				}

				releaseWorker()
				select {
				case <-stopped:
				case <-time.After(2 * time.Second):
					t.Fatalf("iteration %d: %s did not finish", iter, tc.name)
				}
				cancel()
			}
		})
	}
}

func TestSendToChannelAfterStopAllReturnsError(t *testing.T) {
	m := newTestManager()
	_, cancel := startRetireTestWorker(m, "test", &mockChannel{})
	defer cancel()

	if err := m.StopAll(context.Background()); err != nil {
		t.Fatalf("StopAll() error = %v", err)
	}

	err := m.SendToChannel(context.Background(), "test", "chat-1", "after-stop")
	if err == nil {
		t.Fatal("SendToChannel() after StopAll = nil, want error")
	}
	if !strings.Contains(err.Error(), "retired") {
		t.Fatalf("SendToChannel() after StopAll error = %q, want retired worker error", err)
	}
}

func TestDispatchOutboundBlockedDuringWorkerRetirement(t *testing.T) {
	for iter := range 5 {
		m := newTestManager()
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
		defer releaseWorker()

		ch := &mockChannel{
			sendFn: func(_ context.Context, _ bus.OutboundMessage) error {
				select {
				case started <- struct{}{}:
				default:
				}
				<-release
				return nil
			},
		}
		w, cancel := startRetireTestWorker(m, "text", ch)
		defer cancel()
		dispatchCtx, dispatchCancel := context.WithCancel(context.Background())
		defer dispatchCancel()
		dispatched := make(chan struct{})
		go func() {
			m.dispatchOutbound(dispatchCtx)
			close(dispatched)
		}()

		fillQueueBehindBlockedWorker(t, w, "text", started)
		if err := m.bus.PublishOutbound(context.Background(), testOutboundMessage(bus.OutboundMessage{
			Channel: "text",
			ChatID:  "chat-1",
			Content: "raced",
		})); err != nil {
			t.Fatalf("iteration %d: PublishOutbound() error = %v", iter, err)
		}
		// Let the dispatcher pick up the message and block on the full queue.
		time.Sleep(50 * time.Millisecond)

		stopped := make(chan struct{})
		go func() {
			m.UnregisterChannel("text")
			close(stopped)
		}()
		// Keep the worker blocked long enough for UnregisterChannel to retire it.
		time.Sleep(30 * time.Millisecond)
		releaseWorker()

		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: UnregisterChannel did not finish", iter)
		}
		select {
		case <-dispatched:
			t.Fatalf("iteration %d: dispatcher exited after worker retirement", iter)
		default:
		}

		dispatchCancel()
		select {
		case <-dispatched:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: dispatcher did not exit after context cancel", iter)
		}
		cancel()
	}
}

func TestDispatchOutboundMediaBlockedDuringWorkerRetirement(t *testing.T) {
	for iter := range 5 {
		m := newTestManager()
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		var releaseOnce sync.Once
		releaseWorker := func() { releaseOnce.Do(func() { close(release) }) }
		defer releaseWorker()

		ch := &mockMediaChannel{}
		ch.sendMediaFn = func(_ context.Context, _ bus.OutboundMediaMessage) ([]string, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			return nil, nil
		}
		w, cancel := startRetireTestWorker(m, "media", ch)
		defer cancel()
		dispatchCtx, dispatchCancel := context.WithCancel(context.Background())
		defer dispatchCancel()
		dispatched := make(chan struct{})
		go func() {
			m.dispatchOutboundMedia(dispatchCtx)
			close(dispatched)
		}()

		w.mediaQueue <- testOutboundMediaMessage(bus.OutboundMediaMessage{
			Channel: "media",
			ChatID:  "chat-1",
		})
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("media worker did not start sending the in-flight message")
		}
		for range cap(w.mediaQueue) {
			w.mediaQueue <- testOutboundMediaMessage(bus.OutboundMediaMessage{
				Channel: "media",
				ChatID:  "chat-1",
			})
		}
		if err := m.bus.PublishOutboundMedia(context.Background(), bus.OutboundMediaMessage{
			Channel: "media",
			ChatID:  "chat-1",
		}); err != nil {
			t.Fatalf("iteration %d: PublishOutboundMedia() error = %v", iter, err)
		}
		// Let the media dispatcher pick up the message and block on the full queue.
		time.Sleep(50 * time.Millisecond)

		stopped := make(chan struct{})
		go func() {
			m.UnregisterChannel("media")
			close(stopped)
		}()
		// Keep the media worker blocked long enough for UnregisterChannel to retire it.
		time.Sleep(30 * time.Millisecond)
		releaseWorker()

		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: UnregisterChannel did not finish", iter)
		}
		select {
		case <-dispatched:
			t.Fatalf("iteration %d: media dispatcher exited after worker retirement", iter)
		default:
		}

		dispatchCancel()
		select {
		case <-dispatched:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: media dispatcher did not exit after context cancel", iter)
		}
		cancel()
	}
}

func TestSendToChannelConcurrentRetireDeliversAcceptedMessages(t *testing.T) {
	for iter := range 10 {
		m := newTestManager()
		var delivered atomic.Int64
		ch := &mockChannel{
			sendFn: func(_ context.Context, msg bus.OutboundMessage) error {
				if strings.HasPrefix(msg.Content, "race-") {
					delivered.Add(1)
				}
				return nil
			},
		}
		_, cancel := startRetireTestWorker(m, "race", ch)

		var accepted atomic.Int64
		var rejected atomic.Int64
		var wg sync.WaitGroup
		stop := make(chan struct{})
		for sender := range 8 {
			wg.Add(1)
			go func(sender int) {
				defer wg.Done()
				for i := 0; ; i++ {
					select {
					case <-stop:
						return
					default:
					}
					err := m.SendToChannel(
						context.Background(),
						"race",
						"chat-1",
						fmt.Sprintf("race-%d-%d", sender, i),
					)
					if err == nil {
						accepted.Add(1)
						continue
					}
					if !strings.Contains(err.Error(), "retired") && !strings.Contains(err.Error(), "not found") {
						t.Errorf("unexpected SendToChannel() error: %v", err)
					}
					rejected.Add(1)
				}
			}(sender)
		}
		time.Sleep(2 * time.Millisecond)
		m.UnregisterChannel("race")
		close(stop)
		wg.Wait()
		cancel()

		if rejected.Load() == 0 {
			t.Fatalf("iteration %d: expected SendToChannel() calls to be rejected after retirement", iter)
		}
		if got, want := delivered.Load(), accepted.Load(); got != want {
			t.Fatalf(
				"iteration %d: delivered %d messages for %d accepted sends (silent message loss)",
				iter,
				got,
				want,
			)
		}
	}
}
