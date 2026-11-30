package channels

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestToolFeedbackAnimator_UpdateCannotUndoCleanup(t *testing.T) {
	testFeedbackCleanup(t, false)
}

func TestToolFeedbackAnimator_FinalizeCannotUndoCleanup(t *testing.T) {
	testFeedbackCleanup(t, true)
}

func testFeedbackCleanup(t *testing.T, final bool) {
	t.Helper()
	for _, cleanup := range []string{"clear", "stop_all", "replace"} {
		for _, failEdit := range []bool{false, true} {
			name := cleanup + "/success"
			if failEdit {
				name = cleanup + "/failure"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					entered := make(chan struct{})
					release := make(chan struct{})
					finished := make(chan struct{})
					edit := func(context.Context, string, string, string) error {
						close(entered)
						<-release
						if failEdit {
							return errors.New("429 Too Many Requests")
						}
						return nil
					}
					a := NewToolFeedbackAnimator(edit)
					defer a.StopAll()
					a.Record("chat", "old-message", "old feedback")
					go func() {
						if final {
							_, _, _ = a.Finalize(context.Background(), "chat", "final reply", edit)
						} else {
							_, _, _ = a.Update(context.Background(), "chat", "updated feedback")
						}
						close(finished)
					}()
					<-entered
					switch cleanup {
					case "clear":
						a.Clear("chat")
					case "stop_all":
						a.StopAll()
					case "replace":
						a.Record("chat", "new-message", "new turn")
					}
					close(release)
					<-finished
					id, tracked := a.Current("chat")
					if cleanup == "replace" {
						if !tracked || id != "new-message" {
							t.Fatalf("stale update replaced the new turn: id=%q tracked=%v", id, tracked)
						}
					} else if tracked {
						t.Fatalf("update recreated feedback after %s: %q", cleanup, id)
					}
				})
			})
		}
	}
}

func TestToolFeedbackAnimator_ClearCancelsInFlightAnimation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered := make(chan struct{})
		a := NewToolFeedbackAnimator(func(ctx context.Context, _, _, _ string) error {
			close(entered)
			<-ctx.Done()
			return ctx.Err()
		})
		defer a.StopAll()
		a.Record("chat", "message", "feedback")
		<-entered
		start := time.Now()
		a.Clear("chat")
		if elapsed := time.Since(start); elapsed != 0 {
			t.Fatalf("cleanup waited for the edit timeout instead of canceling it: %v", elapsed)
		}
	})
}

func TestToolFeedbackAnimator_StopsAfterEditError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		a := NewToolFeedbackAnimator(func(context.Context, string, string, string) error {
			calls.Add(1)
			return errors.New("429 Too Many Requests: retry after 3600")
		})
		defer a.StopAll()
		a.Record("chat", "message", "feedback")
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("edit attempts after rate-limit error = %d, want 1", got)
		}
		if _, ok := a.Current("chat"); !ok {
			t.Fatal("the message must remain available for explicit cleanup or final delivery")
		}
	})
}

func TestToolFeedbackAnimator_HasBoundedLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		a := NewToolFeedbackAnimator(func(context.Context, string, string, string) error {
			calls.Add(1)
			return nil
		})
		defer a.StopAll()
		a.Record("chat", "message", "feedback")
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		before := calls.Load()
		if before == 0 {
			t.Fatal("animation never ran")
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if got := calls.Load(); got != before {
			t.Fatalf("animation continued after its lifetime: %d additional edits", got-before)
		}
	})
}
