package telegram

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	ta "github.com/mymmrac/telego/telegoapi"

	"github.com/sipeed/picoclaw/pkg/channels"
)

// floodControlCaller shares Telegram's outbound cooldown across normal sends,
// edits, progress, typing and media. Calls fail locally while cooling down, so a
// different producer cannot start another retry storm. Reads, including polling,
// remain available; the channel worker decides how long to wait before retrying.
// Telegram does not include a flood-limit scope in ResponseParameters, so this
// deliberately applies the deadline to all writes by this bot instance.
type floodControlCaller struct {
	caller ta.Caller
	mu     sync.Mutex
	until  time.Time
	cause  *ta.Error
}

func (c *floodControlCaller) Call(ctx context.Context, url string, data *ta.RequestData) (*ta.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	method := url[strings.LastIndex(url, "/")+1:]
	if strings.HasPrefix(method, "get") {
		return c.caller.Call(ctx, url, data)
	}
	c.mu.Lock()
	if time.Now().Before(c.until) {
		err := &floodWaitError{until: c.until, cause: c.cause}
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Unlock()

	response, err := c.caller.Call(ctx, url, data)
	var apiErr *ta.Error
	if response != nil && response.Error != nil {
		apiErr = response.Error
	} else {
		_ = errors.As(err, &apiErr)
	}
	if apiErr == nil || apiErr.ErrorCode != 429 {
		return response, err
	}

	until := time.Now().Add(telegramRetryAfter(apiErr))
	c.mu.Lock()
	if until.After(c.until) {
		c.until, c.cause = until, apiErr
	}
	waitErr := &floodWaitError{until: c.until, cause: c.cause}
	c.mu.Unlock()
	return nil, waitErr
}

type floodWaitError struct {
	until time.Time
	cause *ta.Error
}

func (e *floodWaitError) Error() string {
	return fmt.Sprintf("telegram flood control: retry after %s: %v", e.RetryAfter(), e.cause)
}

func (e *floodWaitError) Unwrap() error { return e.cause }

func (e *floodWaitError) Is(target error) bool { return target == channels.ErrRateLimit }

func (e *floodWaitError) RetryAfter() time.Duration { return max(0, time.Until(e.until)) }

func telegramRetryAfter(err *ta.Error) time.Duration {
	if err.Parameters == nil || err.Parameters.RetryAfter <= 0 {
		return time.Second
	}
	// Avoid overflowing a duration for an invalid/custom API server response.
	const maxSeconds = int64((1<<63 - 1) / time.Second)
	return time.Duration(min(int64(err.Parameters.RetryAfter), maxSeconds)) * time.Second
}

func telegramSendError(err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, channels.ErrRateLimit) {
		return err
	}
	var apiErr *ta.Error
	kind := channels.ErrTemporary
	if errors.As(err, &apiErr) {
		if apiErr.ErrorCode == 429 {
			return &floodWaitError{until: time.Now().Add(telegramRetryAfter(apiErr)), cause: apiErr}
		}
		if apiErr.ErrorCode >= 400 && apiErr.ErrorCode < 500 {
			kind = channels.ErrSendFailed
		}
	}
	return fmt.Errorf("%w: %w", kind, err)
}

func isTelegramParseError(err error) bool {
	var apiErr *ta.Error
	if errors.As(err, &apiErr) && apiErr.ErrorCode != 400 {
		return false
	}
	message := strings.ToLower(err.Error())
	if apiErr == nil && !strings.Contains(message, "bad request") {
		return false
	}
	return strings.Contains(message, "can't parse entities") ||
		strings.Contains(message, "unsupported start tag") ||
		strings.Contains(message, "can't find end tag")
}
