package agent

import (
	"testing"

	"github.com/sipeed/picoclaw/pkg/config"
)

func TestParseThinkingLevel(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  ThinkingLevel
	}{
		{"off", "off", ThinkingOff},
		{"empty", "", ThinkingOff},
		{"low", "low", ThinkingLow},
		{"medium", "medium", ThinkingMedium},
		{"high", "high", ThinkingHigh},
		{"xhigh", "xhigh", ThinkingXHigh},
		{"max", "max", ThinkingMax},
		{"adaptive", "adaptive", ThinkingAdaptive},
		{"unknown", "unknown", ThinkingOff},
		// Case-insensitive and whitespace-tolerant
		{"upper_Medium", "Medium", ThinkingMedium},
		{"upper_HIGH", "HIGH", ThinkingHigh},
		{"mixed_Adaptive", "Adaptive", ThinkingAdaptive},
		{"leading_space", " high", ThinkingHigh},
		{"trailing_space", "low ", ThinkingLow},
		{"both_spaces", " medium ", ThinkingMedium},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseThinkingLevel(tt.input); got != tt.want {
				t.Errorf("parseThinkingLevel(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestMaxThinkingLevelIsScopedToMiniMaxM4(t *testing.T) {
	for _, tt := range []struct {
		provider string
		model    string
		want     bool
	}{
		{"minimax", "MiniMax-M4", true},
		{"", "minimax/MiniMax-M4", true},
		{"minimax", "MiniMax-M2.5", false},
		{"anthropic", "claude-sonnet", false},
	} {
		cfg := &config.ModelConfig{Provider: tt.provider, Model: tt.model, ThinkingLevel: "max"}
		got := thinkingSettingsFromModelConfig(cfg)
		if got.configured != tt.want || (got.level == ThinkingMax) != tt.want {
			t.Errorf("%s/%s: unexpected settings %+v", tt.provider, tt.model, got)
		}
	}
}
