package channels

import (
	"errors"
	"time"
)

// RetryAfterError carries a platform's minimum delay before another attempt.
// Implementations should also match ErrRateLimit through errors.Is.
type RetryAfterError interface {
	error
	RetryAfter() time.Duration
}

var (
	// ErrNotRunning indicates the channel is not running.
	// Manager will not retry.
	ErrNotRunning = errors.New("channel not running")

	// ErrRateLimit indicates the platform returned a rate-limit response (e.g. HTTP 429).
	// Manager honors RetryAfterError when provided, otherwise using a fixed delay.
	ErrRateLimit = errors.New("rate limited")

	// ErrTemporary indicates a transient failure (e.g. network timeout, 5xx).
	// Manager will use exponential backoff and retry.
	ErrTemporary = errors.New("temporary failure")

	// ErrSendFailed indicates a permanent failure (e.g. invalid chat ID, 4xx non-429).
	// Manager will not retry.
	ErrSendFailed = errors.New("send failed")
)
