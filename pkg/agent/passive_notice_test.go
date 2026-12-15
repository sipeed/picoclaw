package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type promptCapturingProvider struct {
	mockProvider
	prompts [][]providers.Message
}

func (p *promptCapturingProvider) Chat(
	ctx context.Context,
	messages []providers.Message,
	tools []providers.ToolDefinition,
	model string,
	opts map[string]any,
) (*providers.LLMResponse, error) {
	p.prompts = append(p.prompts, append([]providers.Message(nil), messages...))
	return p.mockProvider.Chat(ctx, messages, tools, model, opts)
}

// Recording a notice in the session store is not enough: seahorse assembles the
// prompt from its own database. A notice that stops at the store leaves the
// model answering "my book about transistors" without the question it answers.
func TestPassiveNotice_ReachesTheNextPrompt(t *testing.T) {
	for _, manager := range []string{"legacy", "seahorse"} {
		t.Run(manager, func(t *testing.T) {
			cfg := &config.Config{Agents: config.AgentsConfig{Defaults: config.AgentDefaults{
				Workspace:         t.TempDir(),
				ModelName:         "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
				ContextManager:    manager,
			}}}
			provider := &promptCapturingProvider{}
			al := NewAgentLoop(cfg, bus.NewMessageBus(), provider)
			if _, ok := al.contextManager.(*seahorseContextManager); ok != (manager == "seahorse") {
				t.Fatalf("context manager = %T, want %s", al.contextManager, manager)
			}

			inbound := func(content string) bus.InboundMessage {
				return bus.InboundMessage{
					Context: bus.InboundContext{
						Channel:  "voice_bridge",
						ChatID:   "voice_bridge:sess-1",
						ChatType: "direct",
						SenderID: "voice-bridge-user",
					},
					Channel:  "voice_bridge",
					ChatID:   "voice_bridge:sess-1",
					SenderID: "voice-bridge-user",
					Content:  content,
				}
			}

			if !al.handlePassiveNotice(inbound("What did you borrow and never give back?")) {
				t.Fatal("notice was not handled")
			}
			if len(provider.prompts) != 0 {
				t.Fatalf("notice ran %d provider calls, want 0", len(provider.prompts))
			}

			if _, err := al.processMessage(context.Background(), inbound("My book about transistors")); err != nil {
				t.Fatalf("processMessage: %v", err)
			}
			if len(provider.prompts) == 0 {
				t.Fatal("the visitor's turn made no provider call")
			}
			question, answer := -1, -1
			for i, m := range provider.prompts[0] {
				if strings.Contains(m.Content, "never give back?") {
					question = i
				}
				if strings.Contains(m.Content, "transistors") {
					answer = i
				}
			}
			if question < 0 || answer < 0 || question > answer {
				t.Fatalf("prompt has question at %d, answer at %d; want the question first", question, answer)
			}
		})
	}
}
