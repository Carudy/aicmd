package tool

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const paperOpenAlexFixture = `{"meta":{"count":42},"results":[
 {"id":"https://openalex.org/W1","doi":"https://doi.org/10.2478/popets-2019-0026","title":"SoK: Private Decision Tree Evaluation","display_name":"ignored","publication_year":2019,"publication_date":"2019-04-01","type":"article","cited_by_count":98,"relevance_score":17.5,
  "authorships":[{"author":{"display_name":"Ágnes Kiss"}},{"author":{"display_name":"  "}},{"author":{"display_name":"Ada Lovelace"}}],
  "primary_location":{"landing_page_url":"https://doi.org/10.2478/popets-2019-0026","source":{"display_name":"Proceedings on Privacy Enhancing Technologies"}},
  "open_access":{"oa_url":"https://example.org/oa.pdf"},
  "abstract_inverted_index":{"Decision":[0],"trees":[1],"are":[2],"useful":[3],"for":[4],"privacy":[5]}},
 {"id":"https://openalex.org/W2","title":"","display_name":"Only Display Title","publication_year":2020,"publication_date":"","type":"book","abstract_inverted_index":null,"authorships":null,"primary_location":null},
 {"id":"https://openalex.org/W3","title":"DOI only","doi":"https://doi.org/10.1/three","primary_location":null}
]}`

func TestPaperDecodeOpenAlex(t *testing.T) {
	papers, candidates, err := decodePaperOpenAlex([]byte(paperOpenAlexFixture))
	if err != nil {
		t.Fatal(err)
	}
	if candidates != 42 {
		t.Fatalf("candidates = %d", candidates)
	}
	p := papers[0]
	if p.ID != "https://openalex.org/W1" || p.DOI != "10.2478/popets-2019-0026" || p.Title != "SoK: Private Decision Tree Evaluation" || p.Date != "2019-04-01" || p.Type != "article" || p.CitedBy != 98 || p.Score != 17.5 {
		t.Fatalf("metadata: %+v", p)
	}
	if p.Abstract != "Decision trees are useful for privacy" {
		t.Fatalf("abstract = %q", p.Abstract)
	}
	if p.Venue != "Proceedings on Privacy Enhancing Technologies" || p.URL != "https://doi.org/10.2478/popets-2019-0026" {
		t.Fatalf("venue/url: %+v", p)
	}
	if strings.Join(p.Authors, "; ") != "Ágnes Kiss; Ada Lovelace" {
		t.Fatalf("authors = %v", p.Authors)
	}
	// A missing title falls back to display_name, a missing date to the year
	// string, and a missing abstract stays empty rather than an error.
	if papers[1].Title != "Only Display Title" || papers[1].Date != "2020" || papers[1].Abstract != "" || papers[1].Type != "book" {
		t.Fatalf("partial: %+v", papers[1])
	}
	// A work with a DOI and no landing page gets the doi.org URL.
	if papers[2].URL != "https://doi.org/10.1/three" {
		t.Fatalf("doi url: %+v", papers[2])
	}
	// A single-source search names its provider in the header; the per-record
	// Source line only appears in a merged (multi-source) result.
	formatted := (&PaperSearchResult{Source: "openalex", RetrievedAt: time.Now(), Papers: papers}).Format(0)
	if !strings.Contains(formatted, "Cited by: 98") || !strings.Contains(formatted, "Paper search: openalex") {
		t.Fatalf("format: %s", formatted)
	}
}

func TestPaperDecodeOpenAlexRejectsMalformed(t *testing.T) {
	for _, fixture := range []string{`{}`, `null`, `{"meta":{"count":1}}`, `{"results":[]}`, `{"meta":{},"results":{},}`} {
		if _, _, err := decodePaperOpenAlex([]byte(fixture)); err == nil {
			t.Fatalf("accepted %s", fixture)
		}
	}
	papers, candidates, err := decodePaperOpenAlex([]byte(`{"meta":{"count":0},"results":[{},{}]}`))
	if err != nil || candidates != 2 || len(papers) != 2 {
		t.Fatalf("empty records: %v %d %d", err, candidates, len(papers))
	}
}

func TestReconstructAbstract(t *testing.T) {
	if got := reconstructAbstract(nil); got != "" {
		t.Fatalf("nil index: %q", got)
	}
	if got := reconstructAbstract(map[string][]int{"b": {1, 3}, "a": {0, 2}}); got != "a b a b" {
		t.Fatalf("order: %q", got)
	}
	// Out-of-range positions are ignored, not a panic.
	if got := reconstructAbstract(map[string][]int{"x": {0}, "y": {9}}); got != "x" {
		t.Fatalf("range: %q", got)
	}
}

func TestSearchOpenAlexRequest(t *testing.T) {
	t.Setenv("OPENALEX_KEY", "")
	t.Setenv("OPENALEX_API_KEY", "")
	for _, sort := range []string{"relevance", "newest"} {
		t.Run(sort, func(t *testing.T) {
			client := newPaperTestClient(t, func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.URL.Path != "/openalex" || q.Get("search") != "decision tree" || q.Get("per_page") != "2" || q.Get("api_key") != "" {
					t.Errorf("request: %s", r.URL)
				}
				if q.Get("filter") != "publication_year:2020-2024" {
					t.Errorf("filter: %v", q)
				}
				wantSort := "relevance_score:desc"
				if sort == "newest" {
					wantSort = "publication_date:desc"
				}
				if q.Get("sort") != wantSort {
					t.Errorf("sort = %q", q.Get("sort"))
				}
				if !strings.Contains(q.Get("select"), "abstract_inverted_index") || !strings.Contains(q.Get("select"), "cited_by_count") {
					t.Errorf("select = %q", q.Get("select"))
				}
				w.Write([]byte(paperOpenAlexFixture))
			})
			sr, err := client.search(context.Background(), PaperSearchRequest{Source: "openalex", Query: "decision tree", Limit: 2, YearFrom: 2020, YearTo: 2024, Sort: sort}, "")
			if err != nil {
				t.Fatal(err)
			}
			if sr.Source != "openalex" || sr.Match != PaperMatchAny || len(sr.Papers) != 2 || sr.Candidates != 42 {
				t.Fatalf("result: %+v", sr)
			}
		})
	}
	// One year bound uses the date filter instead of the year range; an API key
	// passed on the client becomes the api_key parameter.
	client := newPaperTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("filter") != "from_publication_date:2023-01-01" || q.Get("api_key") != "oa-key" {
			t.Errorf("request: %v", q)
		}
		w.Write([]byte(`{"meta":{"count":1},"results":[]}`))
	})
	client.openalexAPIKey = "oa-key"
	if _, err := client.search(context.Background(), PaperSearchRequest{Source: "openalex", Query: "q", YearFrom: 2023}, "key"); err != nil {
		t.Fatal(err)
	}
}

func TestPaperOpenAlexRejectsMatchAll(t *testing.T) {
	client := newPaperTestClient(t, func(w http.ResponseWriter, r *http.Request) { t.Error("request sent despite unsupported match") })
	if _, err := client.search(context.Background(), PaperSearchRequest{Source: "openalex", Query: "x", Match: PaperMatchAll}, ""); err == nil || !strings.Contains(err.Error(), "arxiv-only") {
		t.Fatalf("error: %v", err)
	}
}

// Several sources are searched at the same time and merged in the order named.
// A failing source is reported in Sources alongside the records another source
// returned, and only a total failure is an error.
func TestPaperMultiSourceMerge(t *testing.T) {
	t.Setenv("OPENALEX_KEY", "")
	t.Setenv("OPENALEX_API_KEY", "")
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.URL.Path {
		case "/openalex":
			w.Write([]byte(`{"meta":{"count":10},"results":[{"id":"W1","title":"OA One","cited_by_count":5,"relevance_score":9}]}`))
		case "/arxiv":
			w.Write([]byte(paperTestFeed(3, paperTestEntry("http://arxiv.org/abs/2401.00001v1", "AR One")+paperTestEntry("http://arxiv.org/abs/2401.00002v1", "AR Two"))))
		case "/crossref":
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("bad query"))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := &paperClient{
		httpClient: server.Client(), arxivEndpoint: server.URL + "/arxiv", crossrefEndpoint: server.URL + "/crossref",
		openalexEndpoint: server.URL + "/openalex",
		arxivLimiter:     newPaperLimiter(0, true), crossrefLimiter: newPaperLimiter(0, false), openalexLimiter: newPaperLimiter(0, false),
	}

	sr, err := client.search(context.Background(), PaperSearchRequest{Source: "openalex,arxiv,crossref", Query: "x", Limit: 2}, "")
	if err != nil {
		t.Fatal(err)
	}
	if sr.Source != "openalex,arxiv,crossref" || len(sr.Sources) != 3 {
		t.Fatalf("result: %+v", sr)
	}
	if !sr.Sources[0].OK || sr.Sources[0].Source != "openalex" || sr.Sources[0].Papers != 1 || sr.Sources[0].Candidates != 10 {
		t.Fatalf("openalex status: %+v", sr.Sources[0])
	}
	if !sr.Sources[1].OK || sr.Sources[1].Source != "arxiv" || sr.Sources[1].Papers != 2 {
		t.Fatalf("arxiv status: %+v", sr.Sources[1])
	}
	if sr.Sources[2].OK || sr.Sources[2].Source != "crossref" || !strings.Contains(sr.Sources[2].Error, "HTTP 400") {
		t.Fatalf("crossref status: %+v", sr.Sources[2])
	}
	// Round-robin interleave: openalex first, then arxiv, in the named order.
	if len(sr.Papers) != 3 || sr.Papers[0].Title != "OA One" || sr.Papers[0].Source != "openalex" || sr.Papers[1].Title != "AR One" || sr.Papers[1].Source != "arxiv" || sr.Papers[2].Title != "AR Two" {
		t.Fatalf("papers: %+v", sr.Papers)
	}
	if sr.Papers[0].Score != 0 {
		t.Fatalf("merged score not cleared: %v", sr.Papers[0].Score)
	}
	if next := sr.NextOffset(); next != 0 {
		t.Fatalf("merged search offered next offset %d", next)
	}
	formatted := sr.Format(0)
	for _, want := range []string{"Sources:", "openalex: ok (10 candidates, 1 papers)", "arxiv: ok (3 candidates, 2 papers)", "crossref: failed:"} {
		if !strings.Contains(formatted, want) {
			t.Errorf("missing %q in:\n%s", want, formatted)
		}
	}
	if hits.Load() != 3 {
		t.Fatalf("hits = %d, want one per source", hits.Load())
	}

	// Every source failing is an error that names each source.
	fail := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("nope"))
	}))
	defer fail.Close()
	client = &paperClient{
		httpClient: fail.Client(), arxivEndpoint: fail.URL + "/arxiv", crossrefEndpoint: fail.URL + "/crossref",
		openalexEndpoint: fail.URL + "/openalex",
		arxivLimiter:     newPaperLimiter(0, true), crossrefLimiter: newPaperLimiter(0, false), openalexLimiter: newPaperLimiter(0, false),
	}
	_, err = client.search(context.Background(), PaperSearchRequest{Source: "openalex,arxiv,crossref", Query: "x"}, "")
	if err == nil || !strings.Contains(err.Error(), "all sources failed") || !strings.Contains(err.Error(), "openalex") || !strings.Contains(err.Error(), "crossref") {
		t.Fatalf("all-fail error: %v", err)
	}
}
