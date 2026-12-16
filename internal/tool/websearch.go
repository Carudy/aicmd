package tool

// Web search with pluggable providers (Brave, Tavily, SearXNG). The model calls one tool;
// which provider answers is a configuration and availability question. Brave is
// preferred because it has its own index and a free tier; Tavily is tried next
// when Brave is missing, refuses a key, or runs out of quota. A failed provider
// is named in the result so a degraded search is visible rather than silent.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Carudy/pai/internal/netproxy"
)

// SearchRequest is one web search call. It decodes from a bare query string or
// an object with options, so a model that only types a query keeps working.
type SearchRequest struct {
	Query      string `json:"query"`
	MaxResults int    `json:"max_results"`
	// Depth is basic (default) or advanced. Only Tavily has it; Brave ignores it.
	Depth string `json:"depth"`
}

// searchMaxResults and searchDefaultResults bound the result count. The model
// can ask for more than the old fixed three — a session that searched the same
// query five times with paraphrases was compensating for a thin result list.
const (
	searchDefaultResults = 5
	searchMaxResults     = 10
)

// DecodeSearchRequest parses a websearch payload, then normalizes it.
func DecodeSearchRequest(payload json.RawMessage) (SearchRequest, error) {
	var req SearchRequest
	var query string
	if err := json.Unmarshal(payload, &query); err == nil {
		req.Query = query
	} else if err := json.Unmarshal(payload, &req); err != nil {
		return SearchRequest{}, errors.New("payload must be a query string or an object with a query field")
	}
	if err := req.Normalize(); err != nil {
		return SearchRequest{}, err
	}
	return req, nil
}

// Normalize trims and bounds the request. Values out of range are clamped, not
// refused: a slightly enthusiastic max_results should not cost a model round.
func (r *SearchRequest) Normalize() error {
	r.Query = strings.TrimSpace(r.Query)
	if r.Query == "" || utf8.RuneCountInString(r.Query) > 1000 {
		return errors.New("search query must contain 1..1000 runes")
	}
	if r.MaxResults == 0 {
		r.MaxResults = searchDefaultResults
	}
	if r.MaxResults < 1 {
		r.MaxResults = 1
	}
	if r.MaxResults > searchMaxResults {
		r.MaxResults = searchMaxResults
	}
	r.Depth = strings.ToLower(strings.TrimSpace(r.Depth))
	switch r.Depth {
	case "", "basic":
		r.Depth = "basic"
	case "advanced":
	default:
		return fmt.Errorf("search depth must be basic or advanced, got %q", r.Depth)
	}
	return nil
}

// SearchItem is a single result from a web search. Content is a short pointer
// at the page rather than its text: fetch reads a page the model wants.
type SearchItem struct {
	URL     string  `json:"url"`
	Title   string  `json:"title"`
	Content string  `json:"content"`
	Score   float64 `json:"score"`
	Age     string  `json:"age,omitempty"`
}

// SearchResult holds the full response from the search API that answered.
type SearchResult struct {
	Provider     string       `json:"provider"`
	Query        string       `json:"query"`
	Answer       string       `json:"answer"`
	Results      []SearchItem `json:"results"`
	ResponseTime float64      `json:"response_time"`
	// Attempted names providers that failed before this one answered, with the
	// reason, e.g. "tavily: search API status 432: ...".
	Attempted []string `json:"attempted,omitempty"`
}

// SearchKeys says which providers are configured and in what order to try them.
// Order is a priority list; empty means the default (brave, then tavily, then
// searxng). Providers without a key (or URL, for searxng) in the list are
// skipped, except an explicitly single one, which errors so a typo in the
// configuration is visible.
type SearchKeys struct {
	Order   []string
	Brave   string
	Tavily  string
	Searxng string
}

// providers builds the ordered searcher list. The named keyless case is an
// error; other keyless providers in the priority list are simply skipped (so
// "tavily, brave" falls through to brave when Tavily has no key) and the
// answer names which provider ran.
func (k SearchKeys) providers() ([]searcher, error) {
	brave := k.Brave
	if brave == "" {
		brave = firstEnv("BRAVE_SEARCH_KEY", "BRAVE_API_KEY")
	}
	tavily := k.Tavily
	if tavily == "" {
		tavily = os.Getenv("TAVILY_API_KEY")
	}
	searxng := strings.TrimSpace(k.Searxng)
	order := k.Order
	if len(order) == 0 {
		order = []string{"brave", "tavily", "searxng"}
	}
	single := len(order) == 1
	var out []searcher
	for _, raw := range order {
		name := strings.ToLower(strings.TrimSpace(raw))
		switch name {
		case "brave":
			if brave == "" {
				if single {
					return nil, errors.New("brave is selected but no key is set: set [tool] brave_api_key or BRAVE_SEARCH_KEY")
				}
				continue
			}
			out = append(out, &braveSearcher{key: brave})
		case "tavily":
			if tavily == "" {
				if single {
					return nil, errors.New("tavily is selected but no key is set: set [tool] tavily_api_key or TAVILY_API_KEY")
				}
				continue
			}
			out = append(out, &tavilySearcher{key: tavily})
		case "searxng":
			if searxng == "" {
				if single {
					return nil, errors.New("searxng is selected but no URL is set: set [tool] searxng_url")
				}
				continue
			}
			out = append(out, &searxngSearcher{baseURL: searxng})
		default:
			return nil, fmt.Errorf("unknown search provider %q (brave, tavily or searxng)", raw)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no web search provider configured: set [tool] brave_api_key (or BRAVE_SEARCH_KEY), [tool] tavily_api_key (or TAVILY_API_KEY), or [tool] searxng_url")
	}
	return out, nil
}

func firstEnv(names ...string) string {
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}
	return ""
}

// searcher is one provider. Search returns the same normalized result shape.
type searcher interface {
	Name() string
	Search(ctx context.Context, req SearchRequest) (*SearchResult, error)
}

// searchHTTP is the client shared by the providers; it carries the configured
// proxy (netproxy). It is a variable so tests can point the endpoints at an
// httptest server.
var searchHTTP = &http.Client{Timeout: 60 * time.Second, Transport: netproxy.CloneTransport()}

// Search runs req against the configured providers in order and returns the
// first answer. A provider that fails is named in Attempted; when every
// provider fails the joined errors say why. A canceled context stops the
// fallback at once — another provider cannot help a request that is over.
func Search(ctx context.Context, req SearchRequest, keys SearchKeys) (*SearchResult, error) {
	providers, err := keys.providers()
	if err != nil {
		return nil, err
	}
	var attempted []string
	for _, p := range providers {
		start := time.Now()
		sr, err := p.Search(ctx, req)
		if err == nil {
			sr.Provider = p.Name()
			sr.Query = req.Query
			sr.ResponseTime = time.Since(start).Seconds()
			sr.Attempted = attempted
			return sr, nil
		}
		attempted = append(attempted, fmt.Sprintf("%s: %v", p.Name(), err))
		if ctx.Err() != nil {
			break
		}
	}
	if len(attempted) == 1 {
		return nil, fmt.Errorf("%s", attempted[0])
	}
	return nil, fmt.Errorf("all search providers failed: %s", strings.Join(attempted, "; "))
}

// Format returns a markdown-like string suitable as agent context.  If the
// API returned an AI-generated answer it is placed first, followed by the
// numbered search results.
func (sr *SearchResult) Format() string {
	var b strings.Builder

	if sr.Provider != "" {
		fmt.Fprintf(&b, "Provider: %s", sr.Provider)
		if len(sr.Attempted) > 0 {
			fmt.Fprintf(&b, " (fell back from %s)", strings.Join(sr.Attempted, "; "))
		}
		b.WriteString("\n")
	}
	if sr.Answer != "" {
		b.WriteString("AI Answer: ")
		b.WriteString(sr.Answer)
		b.WriteString("\n\n---\n\n")
	}

	b.WriteString("Web search results for: ")
	b.WriteString(sr.Query)
	b.WriteString("\n\n")

	for i, r := range sr.Results {
		fmt.Fprintf(&b, "%d. %s", i+1, r.Title)
		if r.Age != "" {
			fmt.Fprintf(&b, " (%s)", r.Age)
		}
		if r.Score > 0 {
			fmt.Fprintf(&b, " (score: %.2f)", r.Score)
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "   URL: %s\n", r.URL)
		if r.Content != "" {
			// Keep content concise for agent context; fetch reads a page in full.
			content := strings.TrimSpace(r.Content)
			if len(content) > 500 {
				content = content[:500] + "…"
			}
			fmt.Fprintf(&b, "   %s\n", content)
		}
		b.WriteString("\n")
	}

	return strings.TrimRight(b.String(), "\n")
}
