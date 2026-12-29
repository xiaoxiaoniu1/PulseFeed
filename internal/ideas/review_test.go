package ideas

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const supportedReview = `{"verdict":"contradicted","claims":[{"text":"80ms","status":"supported","source_ids":[91],"quote":"80ms","reason":"原文一致"}]}`

func reviewPosts() []source {
	return []source{{ID: 91, Handle: "secret_handle", Body: "延迟为80ms", Mine: true}, {ID: 3, Handle: "another_handle", Body: "重试一次"}}
}

func sampleReview() reviewRequest {
	in := reviewRequest{Body: " 复核：80ms。 ", SourceIDs: []int64{91, 3}, Consent: true}
	in.ContentHash = ContentHash(in.Body, in.SourceIDs)
	return in
}

func sendReview(t *testing.T, h *Handler, in reviewRequest) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/ideas/verify", bytes.NewReader(data))
	req.Header.Set("Authorization", "Bearer private-token")
	rec := httptest.NewRecorder()
	h.Verify(rec, req)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("missing no-store")
	}
	if rec.Code != 200 && strings.TrimSpace(in.Body) != "" && strings.Contains(rec.Body.String(), in.Body) {
		t.Error("error echoed draft")
	}
	return rec
}

func checkReviewPayload(t *testing.T, payload []byte, in reviewRequest) {
	t.Helper()
	var req struct {
		Messages []message
		Tools    json.RawMessage
	}
	if json.Unmarshal(payload, &req) != nil || req.Tools != nil || len(req.Messages) != 2 ||
		req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
		t.Fatal("expected a single tool-free review")
	}
	for _, secret := range []string{"draft_id", "version", "user_id", "handle", "90213", "4711", "private-token", in.ContentHash} {
		if bytes.Contains(payload, []byte(secret)) {
			t.Fatal("private review metadata sent to provider")
		}
	}
	want := `{"body":" 复核：80ms。 ","posts":[{"body":"延迟为80ms","id":91,"mine":true},{"body":"重试一次","id":3,"mine":false}]}`
	if req.Messages[1].Content != want {
		t.Fatal("review input must contain only the exact edit and ordered public fields")
	}
}

func TestVerifyUnitHash(t *testing.T) {
	if got := ContentHash(" 复核：80ms。 ", []int64{91, 3, 17}); got != "1d813e3c42793abb4882ee067350873ca41614b1d3be3aff31278cf309aa9174" {
		t.Fatalf("hash=%s", got)
	}
}

func TestVerifyUnitInput(t *testing.T) {
	if got := sendReview(t, New(nil, "", "", ""), reviewRequest{}); got.Code != 503 {
		t.Fatalf("unconfigured: %d", got.Code)
	}
	id, badID := int64(5), int64(0)
	version, badVersion := int32(2), int32(-1)
	for name, change := range map[string]func(*reviewRequest){
		"no consent":  func(in *reviewRequest) { in.Consent = false },
		"no ID":       func(in *reviewRequest) { in.Version = &version },
		"no version":  func(in *reviewRequest) { in.DraftID = &id },
		"invalid ID":  func(in *reviewRequest) { in.DraftID, in.Version = &badID, &version },
		"bad version": func(in *reviewRequest) { in.DraftID, in.Version = &id, &badVersion },
		"empty":       func(in *reviewRequest) { in.Body = "" },
		"blank":       func(in *reviewRequest) { in.Body = " \t " },
		"NUL":         func(in *reviewRequest) { in.Body = "x\x00y" },
		"long":        func(in *reviewRequest) { in.Body = strings.Repeat("文", 281) },
		"no sources":  func(in *reviewRequest) { in.SourceIDs = nil },
		"too many":    func(in *reviewRequest) { in.SourceIDs = []int64{1, 2, 3, 4} },
		"duplicate":   func(in *reviewRequest) { in.SourceIDs = []int64{1, 1} },
		"nonpositive": func(in *reviewRequest) { in.SourceIDs = []int64{0} },
		"hash trim":   func(in *reviewRequest) { in.ContentHash = ContentHash(strings.TrimSpace(in.Body), in.SourceIDs) },
		"hash order":  func(in *reviewRequest) { in.ContentHash = ContentHash(in.Body, []int64{3, 91}) },
		"hash casing": func(in *reviewRequest) { in.ContentHash = strings.ToUpper(in.ContentHash) },
	} {
		t.Run(name, func(t *testing.T) {
			in := sampleReview()
			change(&in)
			if !strings.HasPrefix(name, "hash") {
				in.ContentHash = ContentHash(in.Body, in.SourceIDs)
			}
			if got := sendReview(t, scripted(t, nil, nil), in); got.Code != 400 {
				t.Fatalf("status=%d", got.Code)
			}
		})
	}
}

func TestVerifyUnitResponse(t *testing.T) {
	in := sampleReview()
	h := scripted(t, []message{{Content: supportedReview}}, func(_ int, payload []byte) {
		checkReviewPayload(t, payload, in)
	})
	h.db = &fixtureDB{posts: reviewPosts()}
	rec := sendReview(t, h, in)
	var got reviewResult
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Verdict != "supported" ||
		len(got.Claims) != 1 || got.ContentHash != in.ContentHash || !strings.Contains(rec.Body.String(), `"draft_id":null`) ||
		!strings.Contains(rec.Body.String(), `"version":null`) {
		t.Fatalf("wrong review: %d %s", rec.Code, rec.Body)
	}

	badClaim := `{"text":"80ms","status":"supported","source_ids":[91],"quote":"80ms"}`
	for name, reply := range map[string]message{
		"tool":          tool("a", toolName, `{"query":"80ms"}`),
		"malformed":     {Content: "invalid"},
		"empty":         {Content: `{"claims":[]}`},
		"nine claims":   {Content: `{"claims":[` + strings.Repeat(badClaim+",", 8) + badClaim + `]}`},
		"status":        {Content: strings.Replace(supportedReview, "supported", "partial", 1)},
		"missing post":  {Content: strings.Replace(supportedReview, "[91]", "[91,7]", 1)},
		"wrong post":    {Content: strings.Replace(supportedReview, "[91]", "[3]", 1)},
		"no citation":   {Content: strings.Replace(supportedReview, "[91]", "[]", 1)},
		"altered quote": {Content: strings.Replace(supportedReview, `"quote":"80ms"`, `"quote":" 80ms"`, 1)},
	} {
		t.Run(name, func(t *testing.T) {
			h := scripted(t, []message{reply}, nil)
			h.db = &fixtureDB{posts: reviewPosts()}
			if got := sendReview(t, h, in); got.Code != 502 {
				t.Fatalf("status=%d", got.Code)
			}
		})
	}
}

func TestVerifyUnitTimeout(t *testing.T) {
	h := New(nil, "https://example.invalid", "model", "")
	h.db = &fixtureDB{posts: reviewPosts()}
	calls := 0
	h.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		calls++
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) > 8*time.Second || r.Header.Get("Authorization") != "" {
			t.Error("deadline missing or caller token forwarded")
		}
		return nil, context.DeadlineExceeded
	})
	if rec := sendReview(t, h, sampleReview()); rec.Code != 504 || calls != 1 {
		t.Fatalf("status=%d calls=%d", rec.Code, calls)
	}
}
