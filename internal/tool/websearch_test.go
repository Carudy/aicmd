package tool

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeSearchRequest(t *testing.T) {
	// A bare string is the common shape and must keep working.
	req, err := DecodeSearchRequest(json.RawMessage(`"nginx 429"`))
	if err != nil {
		t.Fatal(err)
	}
	if req.Query != "nginx 429" || req.MaxResults != searchDefaultResults || req.Depth != "basic" {
		t.Fatalf("bare string: %+v", req)
	}
	// An object may carry options; max_results is clamped, not refused.
	req, err = DecodeSearchRequest(json.RawMessage(`{"query":"go","max_results":99,"depth":"ADVANCED"}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.MaxResults != searchMaxResults || req.Depth != "advanced" {
		t.Fatalf("object: %+v", req)
	}
	for _, bad := range []string{`""`, `"   "`, `{"query":"x","depth":"deep"}`, `123`} {
		if _, err := DecodeSearchRequest(json.RawMessage(bad)); err == nil {
			t.Errorf("payload %s accepted", bad)
		}
	}
}

func TestSearchProvidersOrder(t *testing.T) {
	// The provider list falls back to environment variables, so clear the ones a
	// developer machine may carry or the "nothing configured" case is not one.
	t.Setenv("BRAVE_SEARCH_KEY", "")
	t.Setenv("BRAVE_API_KEY", "")
	t.Setenv("TAVILY_API_KEY", "")
	// Auto with both keys: brave first, tavily second.
	providers, err := SearchKeys{Brave: "b", Tavily: "t"}.providers()
	if err != nil {
		t.Fatal(err)
	}
	if len(providers) != 2 || providers[0].Name() != "brave" || providers[1].Name() != "tavily" {
		t.Fatalf("auto order: %v %v", providers[0].Name(), providers[1].Name())
	}
	// Only one key configured: just that one.
	providers, err = SearchKeys{Tavily: "t"}.providers()
	if err != nil || len(providers) != 1 || providers[0].Name() != "tavily" {
		t.Fatalf("tavily only: %v %v", providers, err)
	}
	// A single named provider without a key is an error naming the missing key.
	if _, err := (SearchKeys{Order: []string{"brave"}}).providers(); err == nil || !strings.Contains(err.Error(), "brave_api_key") {
		t.Fatalf("named brave without key: %v", err)
	}
	// A priority list with one keyless provider skips it, keeping the order.
	providers, err = SearchKeys{Order: []string{"tavily", "brave"}, Brave: "b", Tavily: "t"}.providers()
	if err != nil || len(providers) != 2 || providers[0].Name() != "tavily" || providers[1].Name() != "brave" {
		t.Fatalf("priority list: %v %v", providers, err)
	}
	providers, err = SearchKeys{Order: []string{"tavily", "brave"}, Brave: "b"}.providers()
	if err != nil || len(providers) != 1 || providers[0].Name() != "brave" {
		t.Fatalf("priority list with keyless first: %v %v", providers, err)
	}
	// Nothing configured: the error names the keys to set.
	if _, err := (SearchKeys{}).providers(); err == nil || !strings.Contains(err.Error(), "tavily_api_key") {
		t.Fatalf("nothing configured: %v", err)
	}
	// An unknown provider is refused.
	if _, err := (SearchKeys{Order: []string{"google"}, Brave: "b"}).providers(); err == nil {
		t.Fatal("unknown provider accepted")
	}
}

func TestBraveSearchResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Subscription-Token") != "b-key" {
			t.Errorf("brave key header = %q", r.Header.Get("X-Subscription-Token"))
		}
		if r.URL.Query().Get("q") != "go" || r.URL.Query().Get("count") != "4" {
			t.Errorf("brave query = %v", r.URL.Query())
		}
		w.Write([]byte(`{"web":{"results":[{"title":"A","url":"https://a","age":"2 days ago"},{"title":"B","url":"https://b"}]}}`))
	}))
	defer server.Close()

	withSearchEndpoint(t, server)

	sr, err := Search(context.Background(), SearchRequest{Query: "go", MaxResults: 4, Depth: "basic"}, SearchKeys{Brave: "b-key"})
	if err != nil {
		t.Fatal(err)
	}
	if sr.Provider != "brave" || len(sr.Results) != 2 || sr.Results[0].Age != "2 days ago" {
		t.Fatalf("brave result: %+v", sr)
	}
	if got := sr.Format(); !strings.Contains(got, "Provider: brave") || !strings.Contains(got, "Web search results for: go") {
		t.Errorf("format: %s", got)
	}
}

// withSearchEndpoint points both provider URLs and the shared HTTP client at an
// httptest server for the duration of one test. t.Cleanup restores them when the
// test ends — a defer here would restore them before the test body ever ran.
func withSearchEndpoint(t *testing.T, server *httptest.Server) {
	t.Helper()
	savedClient, savedBrave, savedTavily := searchHTTP, braveSearchURL, tavilyURL
	t.Cleanup(func() { searchHTTP, braveSearchURL, tavilyURL = savedClient, savedBrave, savedTavily })
	searchHTTP = server.Client()
	braveSearchURL = server.URL + "/brave"
	tavilyURL = server.URL + "/tavily"
}

// A rejected Brave key (401) must fall through to Tavily, and the result must
// name the provider that failed so the reader can see a degraded search.
func TestSearchFallsBackAndNamesTheFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/brave":
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":"invalid key"}`))
		case "/tavily":
			w.Write([]byte(`{"answer":"the answer","results":[{"title":"T","url":"https://t","content":"snippet","score":0.9}]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	withSearchEndpoint(t, server)

	sr, err := Search(context.Background(), SearchRequest{Query: "go", MaxResults: 3, Depth: "basic"}, SearchKeys{Brave: "b-key", Tavily: "t-key"})
	if err != nil {
		t.Fatal(err)
	}
	if sr.Provider != "tavily" {
		t.Fatalf("provider = %q, want tavily after brave refused the key", sr.Provider)
	}
	if len(sr.Attempted) != 1 || !strings.Contains(sr.Attempted[0], "brave") || !strings.Contains(sr.Attempted[0], "401") {
		t.Fatalf("attempted = %v", sr.Attempted)
	}
	if got := sr.Format(); !strings.Contains(got, "fell back from") || !strings.Contains(got, "AI Answer: the answer") {
		t.Errorf("format: %s", got)
	}
}

// When every provider fails, the error names each one; when the context is
// canceled, the second provider is not called at all.
func TestSearchAllFailAndCanceled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`quota`))
	}))
	defer server.Close()
	withSearchEndpoint(t, server)

	_, err := Search(context.Background(), SearchRequest{Query: "go", Depth: "basic"}, SearchKeys{Brave: "b", Tavily: "t"})
	if err == nil || !strings.Contains(err.Error(), "brave") || !strings.Contains(err.Error(), "tavily") {
		t.Fatalf("all-fail error should name both: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = Search(ctx, SearchRequest{Query: "go", Depth: "basic"}, SearchKeys{Brave: "b", Tavily: "t"})
	if err == nil || !strings.Contains(err.Error(), "brave") || strings.Contains(err.Error(), "tavily") {
		t.Fatalf("canceled context should stop after the first provider: %v", err)
	}
}
