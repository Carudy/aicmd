package config

import "testing"

// The kept verbatim tail is a tenth of the session's own budget, never below 60k
// and never more than half the budget; an explicit keep_tokens is a floor too, so
// raising it can only grow the tail and raising the budget grows it with it.
func TestKeepTokensForDerivation(t *testing.T) {
	cases := []struct {
		name string
		c    ContextConfig
		want int
	}{
		{"default 200k budget keeps the old quarter", ContextConfig{SummarizeAfterTokens: 200000}, 50000},
		{"a 400k budget hits the 60k floor", ContextConfig{SummarizeAfterTokens: 400000}, 60000},
		{"a 666k budget keeps ~66.6k", ContextConfig{SummarizeAfterTokens: 666000}, 66600},
		{"explicit keep_tokens is a floor", ContextConfig{SummarizeAfterTokens: 200000, KeepTokens: 100000}, 100000},
		{"explicit keep_tokens below the share is ignored", ContextConfig{SummarizeAfterTokens: 666000, KeepTokens: 10000}, 66600},
		{"tiny budget capped at half so there is a span to fold", ContextConfig{SummarizeAfterTokens: 32000}, 8000},
		{"no summarize budget uses the elision ceiling", ContextConfig{}, 25000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.KeepTokensFor(); got != tc.want {
				t.Fatalf("KeepTokensFor() = %d, want %d", got, tc.want)
			}
		})
	}
}
