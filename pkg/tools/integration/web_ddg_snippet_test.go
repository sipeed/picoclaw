package integrationtools

import (
	"strings"
	"testing"
)

func TestDuckDuckGoSnippetStaysWithItsResult(t *testing.T) {
	const html = `<div class="result"><a class="result__a" href="https://first.example/">First</a></div>
<div class="result"><a class="result__a" href="https://second.example/">Second</a><a class="result__snippet">Second excerpt</a></div>`
	for _, tc := range []struct {
		count int
		want  string
	}{
		{1, "Results for: query (via DuckDuckGo)\n1. First\n   https://first.example/"},
		{2, "Results for: query (via DuckDuckGo)\n1. First\n   https://first.example/\n2. Second\n   https://second.example/\n   Second excerpt"},
	} {
		got, err := (&DuckDuckGoSearchProvider{}).extractResults(html, tc.count, "query")
		if err != nil || strings.TrimSpace(got) != tc.want {
			t.Errorf("count %d: got %q, err %v; want %q", tc.count, got, err, tc.want)
		}
	}
}
