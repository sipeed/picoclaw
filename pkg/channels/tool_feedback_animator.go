package channels

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/sipeed/picoclaw/pkg/logger"
)

const (
	toolFeedbackAnimationInterval    = 3 * time.Second
	toolFeedbackAnimationMaxDuration = 5 * time.Minute
	toolFeedbackEditTimeout          = 5 * time.Second
)

const initialToolFeedbackAnimationFrame = ""

var toolFeedbackAnimationFrames = []string{"..", "."}

// MaxToolFeedbackAnimationFrameLength returns the largest frame suffix length
// so callers can reserve room before sending messages to length-limited APIs.
func MaxToolFeedbackAnimationFrameLength() int {
	maxLen := len([]rune(initialToolFeedbackAnimationFrame))
	for _, frame := range toolFeedbackAnimationFrames {
		if frameLen := len([]rune(frame)); frameLen > maxLen {
			maxLen = frameLen
		}
	}
	return maxLen
}

type toolFeedbackAnimationState struct {
	messageID   string
	baseContent string
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
}

func newToolFeedbackAnimation(messageID, content string) *toolFeedbackAnimationState {
	ctx, cancel := context.WithTimeout(context.Background(), toolFeedbackAnimationMaxDuration)
	return &toolFeedbackAnimationState{
		messageID:   messageID,
		baseContent: content,
		ctx:         ctx,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
}

type ToolFeedbackAnimator struct {
	mu      sync.Mutex
	editFn  func(ctx context.Context, chatID, messageID, content string) error
	entries map[string]*toolFeedbackAnimationState
}

func NewToolFeedbackAnimator(
	editFn func(ctx context.Context, chatID, messageID, content string) error,
) *ToolFeedbackAnimator {
	return &ToolFeedbackAnimator{
		editFn:  editFn,
		entries: make(map[string]*toolFeedbackAnimationState),
	}
}

func (a *ToolFeedbackAnimator) Current(chatID string) (string, bool) {
	if a == nil || strings.TrimSpace(chatID) == "" {
		return "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry, ok := a.entries[chatID]
	if !ok || strings.TrimSpace(entry.messageID) == "" {
		return "", false
	}
	return entry.messageID, true
}

func (a *ToolFeedbackAnimator) Record(chatID, messageID, content string) {
	if a == nil {
		return
	}
	chatID = strings.TrimSpace(chatID)
	messageID = strings.TrimSpace(messageID)
	content = strings.TrimSpace(content)
	if chatID == "" || messageID == "" || content == "" {
		return
	}

	entry := newToolFeedbackAnimation(messageID, content)

	var previous *toolFeedbackAnimationState
	a.mu.Lock()
	if old, ok := a.entries[chatID]; ok {
		previous = old
	}
	a.entries[chatID] = entry
	a.mu.Unlock()

	stopToolFeedbackAnimation(previous)
	go a.run(chatID, entry)
}

func (a *ToolFeedbackAnimator) Clear(chatID string) {
	if a == nil || strings.TrimSpace(chatID) == "" {
		return
	}
	entry := a.detach(chatID)
	stopToolFeedbackAnimation(entry)
}

func (a *ToolFeedbackAnimator) Take(chatID string) (string, string, bool) {
	if a == nil || strings.TrimSpace(chatID) == "" {
		return "", "", false
	}
	entry := a.detach(chatID)
	if entry == nil || strings.TrimSpace(entry.messageID) == "" {
		return "", "", false
	}
	stopToolFeedbackAnimation(entry)
	return entry.messageID, entry.baseContent, true
}

// Update pauses an existing animation while editing its message. A failed edit
// leaves the message tracked but stopped. Cleanup or a newer Record always wins
// over an in-flight update, so completing an edit cannot resurrect an old turn.
func (a *ToolFeedbackAnimator) Update(ctx context.Context, chatID, content string) (string, bool, error) {
	if a == nil || a.editFn == nil {
		return "", false, nil
	}
	return a.edit(ctx, chatID, InitialAnimatedToolFeedbackContent(content), a.editFn, false)
}

// Finalize stops the animation and edits its message into a final response.
// Failed final edits retain only the stopped message for an explicit retry.
func (a *ToolFeedbackAnimator) Finalize(
	ctx context.Context,
	chatID, content string,
	editFn func(context.Context, string, string, string) error,
) (string, bool, error) {
	return a.edit(ctx, chatID, content, editFn, true)
}

func (a *ToolFeedbackAnimator) edit(
	ctx context.Context,
	chatID, content string,
	editFn func(context.Context, string, string, string) error,
	final bool,
) (string, bool, error) {
	if a == nil || editFn == nil {
		return "", false, nil
	}
	chatID = strings.TrimSpace(chatID)
	a.mu.Lock()
	entry := a.entries[chatID]
	a.mu.Unlock()
	if entry == nil {
		return "", false, nil
	}

	// Keep the stopped entry visible to Clear/StopAll while the edit is in
	// flight. Removing it here would allow a later failed edit to undo cleanup.
	stopToolFeedbackAnimation(entry)
	if err := editFn(ctx, chatID, entry.messageID, content); err != nil {
		return "", true, err
	}

	a.mu.Lock()
	if a.entries[chatID] == entry {
		if final {
			delete(a.entries, chatID)
		} else {
			next := newToolFeedbackAnimation(entry.messageID, content)
			a.entries[chatID] = next
			go a.run(chatID, next)
		}
	}
	a.mu.Unlock()
	return entry.messageID, true, nil
}

func (a *ToolFeedbackAnimator) StopAll() {
	if a == nil {
		return
	}
	a.mu.Lock()
	entries := make([]*toolFeedbackAnimationState, 0, len(a.entries))
	for chatID, entry := range a.entries {
		entries = append(entries, entry)
		delete(a.entries, chatID)
	}
	a.mu.Unlock()

	for _, entry := range entries {
		stopToolFeedbackAnimation(entry)
	}
}

func (a *ToolFeedbackAnimator) detach(chatID string) *toolFeedbackAnimationState {
	if a == nil || strings.TrimSpace(chatID) == "" {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	entry := a.entries[chatID]
	delete(a.entries, chatID)
	return entry
}

func (a *ToolFeedbackAnimator) run(chatID string, entry *toolFeedbackAnimationState) {
	defer close(entry.done)
	defer entry.cancel()

	ticker := time.NewTicker(toolFeedbackAnimationInterval)
	defer ticker.Stop()

	frameIdx := 1

	for {
		select {
		case <-entry.ctx.Done():
			if errors.Is(entry.ctx.Err(), context.DeadlineExceeded) {
				logger.WarnC("channels", "Tool feedback animation reached its maximum duration")
			}
			return
		case <-ticker.C:
			if entry.ctx.Err() != nil || a.editFn == nil {
				continue
			}
			frame := toolFeedbackAnimationFrames[frameIdx%len(toolFeedbackAnimationFrames)]
			content := formatAnimatedToolFeedbackContent(entry.baseContent, frame)
			ctx, cancel := context.WithTimeout(entry.ctx, toolFeedbackEditTimeout)
			err := a.editFn(ctx, chatID, entry.messageID, content)
			cancel()
			if err != nil {
				if entry.ctx.Err() == nil {
					logger.WarnC("channels", "Tool feedback animation stopped after an edit error")
				}
				return
			}
			frameIdx++
		}
	}
}

func InitialAnimatedToolFeedbackContent(baseContent string) string {
	return formatAnimatedToolFeedbackContent(baseContent, initialToolFeedbackAnimationFrame)
}

func formatAnimatedToolFeedbackContent(baseContent, frame string) string {
	baseContent = strings.TrimSpace(baseContent)
	frame = strings.TrimSpace(frame)
	if baseContent == "" {
		return ""
	}
	if frame == "" {
		return baseContent
	}
	lineBreak := strings.IndexByte(baseContent, '\n')
	if lineBreak < 0 {
		return appendToolFeedbackFrame(baseContent, frame)
	}
	return appendToolFeedbackFrame(baseContent[:lineBreak], frame) + baseContent[lineBreak:]
}

func appendToolFeedbackFrame(firstLine, frame string) string {
	firstLine = strings.TrimSpace(firstLine)
	frame = strings.TrimSpace(frame)
	if firstLine == "" {
		return ""
	}
	if frame == "" {
		return firstLine
	}

	openTick := strings.IndexByte(firstLine, '`')
	if openTick >= 0 {
		if closeOffset := strings.IndexByte(firstLine[openTick+1:], '`'); closeOffset >= 0 {
			closeTick := openTick + 1 + closeOffset
			return firstLine[:closeTick] + frame + firstLine[closeTick:]
		}
	}

	return firstLine + frame
}

func stopToolFeedbackAnimation(entry *toolFeedbackAnimationState) {
	if entry == nil {
		return
	}
	entry.cancel()
	<-entry.done
}
