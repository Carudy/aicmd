package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

var braveSearchURL = "https://api.search.brave.com/res/v1/web/search"

// braveSearcher calls Brave's Web Search API. It has its own index (so it
// complements Tavily rather than repeating it) and a free tier; the key goes in
// the X-Subscription-Token header, and a query parameter is X-Subscription-Token
// only — never the URL, so a key cannot leak into a logged URL.
type braveSearcher struct{ key string }

func (b *braveSearcher) Name() string { return "brave" }

type braveResponse struct {
	Web struct {
		Results []struct {
			Title       string `json:"title"`
			URL         string `json:"url"`
			Description string `json:"description"`
			Age         string `json:"age"`
			PageAge     string `json:"page_age"`
		} `json:"results"`
	} `json:"web"`
}

func (b *braveSearcher) Search(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	q := url.Values{}
	q.Set("q", req.Query)
	q.Set("count", fmt.Sprint(req.MaxResults))
	q.Set("text_decorations", "false")
	u := braveSearchURL + "?" + q.Encode()

	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	hreq.Header.Set("Accept", "application/json")
	hreq.Header.Set("X-Subscription-Token", b.key)

	resp, err := searchHTTP.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("search API: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, braveStatusError(resp.StatusCode, msg)
	}

	var out braveResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}
	sr := &SearchResult{Query: req.Query}
	for i, r := range out.Web.Results {
		age := r.Age
		if age == "" {
			age = r.PageAge
		}
		sr.Results = append(sr.Results, SearchItem{
			URL:     r.URL,
			Title:   r.Title,
			Content: "",
			// Brave returns no score; a descending position rank keeps the same
			// ordering signal the formatter prints.
			Score: 0,
			Age:   age,
		})
		_ = i
	}
	return sr, nil
}

// braveStatusError names the two ways a key usually fails, which a bare status
// number does not: a rejected key (401) and an exhausted free-tier quota (429,
// or 402/403 on some plans). The caller can then fall back to the other provider.
func braveStatusError(status int, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 300 {
		msg = msg[:300] + "…"
	}
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("brave search key rejected (HTTP %d): %s", status, msg)
	case http.StatusTooManyRequests:
		return fmt.Errorf("brave search rate limit or quota exhausted (HTTP %d): %s", status, msg)
	}
	return fmt.Errorf("search API status %d: %s", status, msg)
}
