package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// decodePaperOpenAlex turns an OpenAlex /works response into Paper records.
// OpenAlex returns abstracts as an inverted index (word -> positions), which is
// rebuilt here in position order; the index can also be null.
func decodePaperOpenAlex(body []byte) ([]Paper, int, error) {
	type authorship struct {
		Author struct {
			DisplayName string `json:"display_name"`
		} `json:"author"`
	}
	type location struct {
		LandingPageURL string `json:"landing_page_url"`
		Source         *struct {
			DisplayName string `json:"display_name"`
		} `json:"source"`
	}
	type work struct {
		ID              string       `json:"id"`
		DOI             string       `json:"doi"`
		Title           string       `json:"title"`
		DisplayName     string       `json:"display_name"`
		PublicationYear int          `json:"publication_year"`
		PublicationDate string       `json:"publication_date"`
		Type            string       `json:"type"`
		CitedByCount    int          `json:"cited_by_count"`
		RelevanceScore  float64      `json:"relevance_score"`
		Authorships     []authorship `json:"authorships"`
		PrimaryLocation *location    `json:"primary_location"`
		OpenAccess      struct {
			OAURL string `json:"oa_url"`
		} `json:"open_access"`
		AbstractInvertedIndex map[string][]int `json:"abstract_inverted_index"`
	}
	var envelope struct {
		Meta *struct {
			Count int `json:"count"`
		} `json:"meta"`
		Results *[]work `json:"results"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, 0, fmt.Errorf("decode OpenAlex response: %w", err)
	}
	if envelope.Meta == nil || envelope.Results == nil {
		return nil, 0, fmt.Errorf("malformed OpenAlex response: expected meta and results")
	}
	papers := make([]Paper, 0, len(*envelope.Results))
	for _, w := range *envelope.Results {
		p := Paper{
			ID: w.ID, Title: w.Title, Type: w.Type, CitedBy: w.CitedByCount,
			Date: w.PublicationDate, Score: w.RelevanceScore,
		}
		if p.Title == "" {
			p.Title = w.DisplayName
		}
		if p.Date == "" && w.PublicationYear > 0 {
			p.Date = strconv.Itoa(w.PublicationYear)
		}
		p.DOI = strings.TrimPrefix(w.DOI, "https://doi.org/")
		p.Abstract = reconstructAbstract(w.AbstractInvertedIndex)
		if w.PrimaryLocation != nil {
			p.URL = w.PrimaryLocation.LandingPageURL
			if w.PrimaryLocation.Source != nil {
				p.Venue = w.PrimaryLocation.Source.DisplayName
			}
		}
		if p.URL == "" && p.DOI != "" {
			doiURL := url.URL{Scheme: "https", Host: "doi.org", Path: "/" + p.DOI}
			p.URL = doiURL.String()
		}
		if p.URL == "" && w.OpenAccess.OAURL != "" {
			p.URL = w.OpenAccess.OAURL
		}
		for _, a := range w.Authorships {
			if name := paperText(a.Author.DisplayName, ""); name != "" {
				p.Authors = append(p.Authors, name)
			}
		}
		papers = append(papers, p)
	}
	candidates := envelope.Meta.Count
	if candidates < len(papers) {
		candidates = len(papers)
	}
	return papers, candidates, nil
}

// reconstructAbstract rebuilds prose from OpenAlex's inverted index: each word
// is stored with the positions it appears at. A missing index is an empty
// abstract, not an error.
func reconstructAbstract(index map[string][]int) string {
	if len(index) == 0 {
		return ""
	}
	total := 0
	for _, positions := range index {
		total += len(positions)
	}
	words := make([]string, total)
	for word, positions := range index {
		for _, pos := range positions {
			if pos >= 0 && pos < total {
				words[pos] = word
			}
		}
	}
	return paperText(strings.Join(words, " "), "")
}

// openAlexEndpoint is a variable so tests can point it at an httptest server.
var openAlexEndpoint = "https://api.openalex.org/works"

// searchOpenAlex queries OpenAlex /works: search by free text with the year
// range as a filter, sort by relevance score (or newest publication date), and
// keep the fields the Paper record needs. A free API key raises the budget; one
// is read from the environment when the config does not name it.
func (c *paperClient) searchOpenAlex(ctx context.Context, req PaperSearchRequest, apiKey string) (*PaperSearchResult, error) {
	if req.Match == PaperMatchAll {
		return nil, fmt.Errorf("papersearch match=all is arxiv-only; openalex relevance-ranks keywords")
	}
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		for _, env := range []string{"OPENALEX_API_KEY", "OPENALEX_KEY"} {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				apiKey = v
				break
			}
		}
	}
	values := url.Values{}
	values.Set("search", req.Query)
	values.Set("per_page", strconv.Itoa(req.Limit))
	values.Set("page", strconv.Itoa(req.Offset/req.Limit+1))
	values.Set("select", "id,doi,title,display_name,publication_year,publication_date,type,cited_by_count,relevance_score,authorships,primary_location,open_access,abstract_inverted_index")
	if req.Sort == "newest" {
		values.Set("sort", "publication_date:desc")
	} else {
		values.Set("sort", "relevance_score:desc")
	}
	var filters []string
	if req.YearFrom != 0 && req.YearTo != 0 {
		filters = append(filters, fmt.Sprintf("publication_year:%d-%d", req.YearFrom, req.YearTo))
	} else if req.YearFrom != 0 {
		filters = append(filters, fmt.Sprintf("from_publication_date:%04d-01-01", req.YearFrom))
	} else if req.YearTo != 0 {
		filters = append(filters, fmt.Sprintf("to_publication_date:%04d-12-31", req.YearTo))
	}
	if len(filters) != 0 {
		values.Set("filter", strings.Join(filters, ","))
	}
	if apiKey != "" {
		values.Set("api_key", apiKey)
	}

	endpoint := c.openalexEndpoint
	if endpoint == "" {
		endpoint = openAlexEndpoint
	}
	body, err := c.fetch(ctx, endpoint+"?"+values.Encode(), "openalex", c.openalexLimiter)
	if err != nil {
		return nil, err
	}
	papers, candidates, err := decodePaperOpenAlex(body)
	if err != nil {
		return nil, fmt.Errorf("papersearch openalex: %w", err)
	}
	if len(papers) > req.Limit {
		papers = papers[:req.Limit]
	}
	return &PaperSearchResult{
		Source: "openalex", Query: req.Query, QuerySent: req.Query, Match: PaperMatchAny,
		Candidates: candidates, Offset: req.Offset, YearFrom: req.YearFrom, YearTo: req.YearTo,
		Sort: req.Sort, RetrievedAt: time.Now().UTC(), Papers: papers,
	}, nil
}
