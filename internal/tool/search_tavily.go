package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

var tavilyURL = "https://api.tavily.com/search"

// tavilySearcher calls Tavily. It is the fallback when Brave is unconfigured or
// refuses the key: Tavily has an AI answer and returns article content, which
// Brave does not.
type tavilySearcher struct{ key string }

func (t *tavilySearcher) Name() string { return "tavily" }

type tavilyResponse struct {
	Answer  string `json:"answer"`
	Results []struct {
		URL     string  `json:"url"`
		Title   string  `json:"title"`
		Content string  `json:"content"`
		Score   float64 `json:"score"`
	} `json:"results"`
}

func (t *tavilySearcher) Search(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	body := map[string]any{
		"query":          req.Query,
		"search_depth":   req.Depth,
		"include_answer": true,
		"max_results":    req.MaxResults,
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, tavilyURL, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+t.key)

	resp, err := searchHTTP.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("search API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, tavilyStatusError(resp.StatusCode, msg)
	}

	var out tavilyResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	sr := &SearchResult{Query: req.Query, Answer: strings.TrimSpace(out.Answer)}
	for _, r := range out.Results {
		sr.Results = append(sr.Results, SearchItem{
			URL: r.URL, Title: r.Title, Content: r.Content, Score: r.Score,
		})
	}
	return sr, nil
}

// tavilyStatusError names the quota and key failures so the result says which
// provider was tried and why it stopped.
func tavilyStatusError(status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("tavily search key rejected (HTTP %d): %s", status, msg)
	case http.StatusTooManyRequests:
		return fmt.Errorf("tavily search quota exhausted (HTTP %d): %s", status, msg)
	}
	return fmt.Errorf("search API status %d: %s", status, msg)
}
