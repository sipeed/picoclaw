package agent

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/sipeed/picoclaw/pkg/bus"
	"github.com/sipeed/picoclaw/pkg/config"
	"github.com/sipeed/picoclaw/pkg/providers"
)

type immediateErrorProvider struct {
	err error
}

func (p *immediateErrorProvider) Chat(
	ctx context.Context,
	messages []providers.Message,
	tools []providers.ToolDefinition,
	model string,
	opts map[string]any,
) (*providers.LLMResponse, error) {
	return nil, p.err
}

func (p *immediateErrorProvider) GetDefaultModel() string {
	return "error-model"
}

func newPicoErrorTestLoop(t *testing.T, provider providers.LLMProvider) (*AgentLoop, *bus.MessageBus) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "agent-pico-error-*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	cfg := &config.Config{
		Agents: config.AgentsConfig{
			Defaults: config.AgentDefaults{
				Workspace:         tmpDir,
				ModelName:         "test-model",
				MaxTokens:         4096,
				MaxToolIterations: 10,
			},
		},
	}
	msgBus := bus.NewMessageBus()
	return NewAgentLoop(cfg, msgBus, provider), msgBus
}

func TestProcessMessageSync_ErrorSignalCarriesInboundRequestID(t *testing.T) {
	al, msgBus := newPicoErrorTestLoop(t, &immediateErrorProvider{
		err: errors.New("provider rejected request"),
	})
	msg := bus.NormalizeInboundMessage(bus.InboundMessage{
		Context: bus.InboundContext{
			Channel:   "pico",
			ChatID:    "pico:session-1",
			ChatType:  "direct",
			SenderID:  "pico-user",
			MessageID: "req-123",
		},
		Content:    "hello",
		SessionKey: "session-1",
		Channel:    "pico",
		ChatID:     "pico:session-1",
		MessageID:  "req-123",
	})

	al.processMessageSync(context.Background(), msg)

	select {
	case outbound := <-msgBus.OutboundChan():
		if outbound.Context.Raw[metadataKeyErrorSignal] != providerErrorSignal {
			t.Fatalf("error signal = %q, want %q",
				outbound.Context.Raw[metadataKeyErrorSignal], providerErrorSignal)
		}
		if outbound.Context.Raw[metadataKeyRequestID] != "req-123" {
			t.Fatalf("request id = %q, want req-123", outbound.Context.Raw[metadataKeyRequestID])
		}
		if outbound.Context.Raw[metadataKeyOutboundKind] != outboundKindFinal {
			t.Fatalf("outbound kind = %q, want %q",
				outbound.Context.Raw[metadataKeyOutboundKind], outboundKindFinal)
		}
	case <-time.After(time.Second):
		t.Fatal("expected error outbound message")
	}
}

func TestPublishResponseIfNeeded_OrdinaryAnswerHasNoErrorSignal(t *testing.T) {
	al, msgBus := newPicoErrorTestLoop(t, &immediateErrorProvider{})
	al.PublishResponseIfNeeded(
		context.Background(), "pico", "pico:session-1", "session-1",
		"Error processing message: ordinary model answer",
	)

	select {
	case outbound := <-msgBus.OutboundChan():
		if _, ok := outbound.Context.Raw[metadataKeyErrorSignal]; ok {
			t.Fatalf("ordinary answer unexpectedly carried error signal: %+v", outbound.Context.Raw)
		}
		if _, ok := outbound.Context.Raw[metadataKeyRequestID]; ok {
			t.Fatalf("ordinary answer unexpectedly carried request id: %+v", outbound.Context.Raw)
		}
	case <-time.After(time.Second):
		t.Fatal("expected ordinary outbound message")
	}
}
