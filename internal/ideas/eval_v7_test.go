package ideas

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

type v7Case struct {
	Name, Body, Topic, Want string
	Posts                   []source
	Reply                   json.RawMessage
	Statuses                []string
	Queries, Searches       []string
	Sources                 []int64
}

type rate struct{ hits, total int }

func (r *rate) count(hit bool) {
	r.total++
	if hit {
		r.hits++
	}
}

type v7Metrics struct {
	quotes, support, contradictions, refusals, useful rate
}

// Count nonempty quoted spans, including deliberately corrupted model output.
func (m *v7Metrics) quote(posts []source, ids []int64, quote string) {
	if quote != "" {
		m.quotes.count(slices.ContainsFunc(posts, func(p source) bool {
			return slices.Contains(ids, p.ID) && strings.Contains(p.Body, quote)
		}))
	}
}

func (e v7Case) review(t *testing.T, m *v7Metrics) {
	var model struct{ Claims []reviewClaim }
	if err := json.Unmarshal(e.Reply, &model); err != nil {
		t.Fatal(err)
	}
	for _, c := range model.Claims {
		m.quote(e.Posts, c.SourceIDs, c.Quote)
	}
	in := reviewRequest{Consent: true, Body: e.Body}
	for _, p := range e.Posts {
		in.SourceIDs = append(in.SourceIDs, p.ID)
	}
	in.ContentHash = ContentHash(in.Body, in.SourceIDs)
	h := scripted(t, []message{{Content: string(e.Reply)}}, nil)
	h.db = &fixtureDB{posts: e.Posts}
	rec := sendReview(t, h, in)
	if e.Want == "invalid" {
		if rec.Code != 502 {
			t.Errorf("invalid evidence: status=%d, want 502", rec.Code)
		}
		return
	}
	var result reviewResult
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &result) != nil || result.ContentHash != in.ContentHash {
		t.Fatalf("review failed: %d %s", rec.Code, rec.Body)
	}
	if e.Want == "supported" {
		m.refusals.count(result.Verdict == "insufficient")
	}
	if result.Verdict != e.Want || len(result.Claims) != len(e.Statuses) {
		t.Fatalf("got %s (%d claims), want %s (%d claims)", result.Verdict, len(result.Claims), e.Want, len(e.Statuses))
	}
	for i, want := range e.Statuses {
		c := result.Claims[i]
		if c.Status != want || !strings.Contains(e.Body, c.Text) || c.Reason == "" {
			t.Errorf("claim %d: got %+v, want %s", i, c, want)
		}
		if want != "not_checkable" {
			m.support.count(c.Status == "supported")
		}
		if want == "contradicted" {
			m.contradictions.count(c.Status == want)
		}
	}
}

func (e v7Case) agent(t *testing.T, m *v7Metrics) {
	var replies []message
	for i, query := range e.Queries {
		args, _ := json.Marshal(map[string]string{"query": query})
		replies = append(replies, tool(fmt.Sprint(i), toolName, string(args)))
	}
	replies = append(replies, message{Content: string(e.Reply)})
	r := run{Handler: scripted(t, replies, nil)}
	var searches []string
	seen := map[int64]bool{}
	got, err := r.agent(t.Context(), e.Topic, nil, func(ctx context.Context, q string) ([]source, error) {
		searches = append(searches, q)
		hits, err := (example{Posts: e.Posts}).search(ctx, q)
		useful := false
		for _, p := range hits {
			if !seen[p.ID] && slices.Contains(e.Sources, p.ID) {
				useful = true
			}
			seen[p.ID] = true
		}
		m.useful.count(useful)
		return hits, err
	})
	m.refusals.count(err == errNoSources)
	var ids []int64
	for _, p := range got.Sources {
		ids = append(ids, p.ID)
	}
	if err != nil || got.EvidenceStatus != e.Want || !slices.Equal(ids, e.Sources) ||
		!slices.Equal(searches, e.Searches) || r.calls != len(replies) || len(got.Claims) == 0 {
		t.Fatalf("err=%v evidence=%s sources=%v searches=%q calls=%d", err, got.EvidenceStatus, ids, searches, r.calls)
	}
	for _, c := range got.Claims {
		for _, ev := range c.Evidence {
			m.quote(got.Sources, []int64{ev.SourceID}, ev.Quote)
		}
	}
}

func TestEvalV7(t *testing.T) {
	data, err := os.ReadFile("testdata/ideas_v7.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []v7Case
	if err := json.Unmarshal(data, &cases); err != nil || len(cases) < 14 {
		t.Fatalf("cases=%d err=%v", len(cases), err)
	}
	var m v7Metrics
	for _, e := range cases {
		t.Run(e.Name, func(t *testing.T) {
			if len(e.Queries) == 0 {
				e.review(t, &m)
			} else {
				e.agent(t, &m)
			}
		})
	}
	// Scripted regression metrics, not live model accuracy.
	t.Logf("QuoteHitRate=%d/%d (exact cited spans / all nonempty quotes, including faults)", m.quotes.hits, m.quotes.total)
	t.Logf("ClaimSupportRate=%d/%d (supported / checkable valid review claims)", m.support.hits, m.support.total)
	t.Logf("ContradictionRecall=%d/%d (detected / expected contradictions)", m.contradictions.hits, m.contradictions.total)
	t.Logf("FalseRefusalRate=%d/%d (refusals / fully supported reviews and answerable searches)", m.refusals.hits, m.refusals.total)
	t.Logf("UsefulSearchRatio=%d/%d (new cited posts found / executed searches by round)", m.useful.hits, m.useful.total)
}
