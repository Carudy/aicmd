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

// searxngSearcher calls a self-hosted SearXNG metasearch instance. It needs no
// key: it is configured by URL, and only a JSON-enabled instance answers
// /search?format=json (without it the instance returns HTML, which the caller
// sees as an error so the next provider is tried).
//
// SearXNG aggregates several engines per query, so results carry the engine that
// returned them, may repeat a URL, and some engines regularly time out —
// unresponsive_engines is normal, not a failure. There is no AI answer, no depth
// setting and no result-count parameter: the caller slices to max_results.
type searxngSearcher struct{ baseURL string }

func (s *searxngSearcher) Name() string { return "searxng" }

type searxngResponse struct {
	Query              string            `json:"query"`
	Results            []searxngResult   `json:"results"`
	Answers            []json.RawMessage `json:"answers"`
	UnresponsiveEngine [][]any           `json:"unresponsive_engines"`
}

type searxngResult struct {
	Title         string   `json:"title"`
	URL           string   `json:"url"`
	Content       string   `json:"content"`
	Score         float64  `json:"score"`
	Engine        string   `json:"engine"`
	Engines       []string `json:"engines"`
	PublishedDate *string  `json:"publishedDate"`
	PubDate       string   `json:"pubdate"`
}

func (s *searxngSearcher) Search(ctx context.Context, req SearchRequest) (*SearchResult, error) {
	base := strings.TrimRight(s.baseURL, "/")
	q := url.Values{}
	q.Set("q", req.Query)
	q.Set("format", "json")
	u := base + "/search?" + q.Encode()

	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	hreq.Header.Set("Accept", "application/json")

	resp, err := searchHTTP.Do(hreq)
	if err != nil {
		return nil, fmt.Errorf("search API: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, searxngStatusError(resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	// A misconfigured instance answers 200 with an HTML error page when
	// format=json is not enabled; decoding it as JSON would say "ok".
	if ct := resp.Header.Get("Content-Type"); ct != "" && !strings.Contains(strings.ToLower(ct), "json") {
		return nil, fmt.Errorf("searxng answered with %s, not JSON: enable json in search.formats of the instance's settings.yml", ct)
	}

	var out searxngResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode response: %w", err)
	}

	sr := &SearchResult{Query: req.Query}
	seen := map[string]bool{}
	for _, r := range out.Results {
		if r.URL == "" || seen[r.URL] {
			continue
		}
		seen[r.URL] = true
		age := ""
		if r.PublishedDate != nil {
			age = *r.PublishedDate
		}
		if age == "" {
			age = r.PubDate
		}
		content := strings.TrimSpace(r.Content)
		if r.Engine != "" && content != "" {
			// The engine tells a reader where a hit came from when engines disagree.
			content = content + " (" + r.Engine + ")"
		}
		sr.Results = append(sr.Results, SearchItem{
			URL: r.URL, Title: r.Title, Content: content, Score: r.Score, Age: age,
		})
		if len(sr.Results) >= req.MaxResults {
			break
		}
	}
	if len(sr.Results) == 0 {
		if len(out.UnresponsiveEngine) > 0 {
			names := make([]string, 0, len(out.UnresponsiveEngine))
			for _, e := range out.UnresponsiveEngine {
				if len(e) > 0 {
					names = append(names, fmt.Sprint(e[0]))
				}
			}
			return nil, fmt.Errorf("searxng returned no results (%d engines unresponsive: %s)", len(names), strings.Join(names, ", "))
		}
		return nil, fmt.Errorf("searxng returned no results")
	}
	return sr, nil
}

// searxngStatusError names the common misconfiguration — a non-json format
// gives a 403 Flask HTML page on some versions — so the next provider is tried
// with a message that says what to fix.
func searxngStatusError(status int, contentType string, body []byte) error {
	msg := strings.TrimSpace(string(body))
	if len(msg) > 200 {
		msg = msg[:200] + "…"
	}
	if status == http.StatusForbidden && strings.Contains(strings.ToLower(contentType), "html") {
		return fmt.Errorf("searxng refused json (HTTP 403): enable json in search.formats of the instance's settings.yml")
	}
	return fmt.Errorf("search API status %d: %s", status, msg)
}
