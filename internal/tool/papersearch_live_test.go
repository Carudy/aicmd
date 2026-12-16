package tool

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// TestPaperSearchLive queries the real providers. It is skipped unless
// PAI_LIVE_PAPER=1 is set, because it needs the network and spends a little of
// OpenAlex's free budget.
func TestPaperSearchLive(t *testing.T) {
	if os.Getenv("PAI_LIVE_PAPER") != "1" {
		t.Skip("set PAI_LIVE_PAPER=1 to query the live providers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	sr, err := PaperSearch(ctx, PaperSearchRequest{Query: "private decision tree evaluation", Limit: 3}, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Log(sr.Format(0))
	if len(sr.Sources) != 3 {
		t.Fatalf("sources = %+v", sr.Sources)
	}
	okSources := 0
	for _, s := range sr.Sources {
		if s.OK {
			okSources++
		}
	}
	if okSources == 0 || len(sr.Papers) == 0 {
		t.Fatalf("no live source answered: %+v", sr.Sources)
	}
	if !strings.Contains(sr.Format(0), "Sources:") {
		t.Fatal("merged header missing")
	}
}
