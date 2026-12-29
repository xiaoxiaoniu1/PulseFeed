package ideas

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

const anchoredReply = `{"body":"延迟80ms，重试一次。","reason":"结合两帖","source_ids":[91,3],"claims":[
	{"text":" 延迟80ms ","evidence":[{"source_id":91,"quote":" 80ms "},{"source_id":91,"quote":"80ms"}]},
	{"text":"重试一次","evidence":[{"source_id":3,"quote":"重试一次"}]}]}`

func TestAnchors(t *testing.T) {
	candidates := reviewPosts()
	result, err := verify(anchoredReply, candidates)
	if err != nil || result.EvidenceStatus != "anchored" || len(result.Claims) != 2 ||
		result.Claims[0].Text != "延迟80ms" || !slices.Equal(result.Claims[0].Evidence, []Evidence{{91, "80ms"}}) {
		t.Fatalf("anchors=%+v err=%v", result, err)
	}
	legacy := `{"body":"延迟80ms","reason":"延迟","source_ids":[91]}`
	result, err = verify(legacy, candidates)
	if err != nil || result.EvidenceStatus != "sources_only" || len(result.Claims) != 0 {
		t.Fatalf("legacy=%+v err=%v", result, err)
	}
	ev := `{"source_id":91,"quote":"80ms"}`
	claim := `{"text":"80ms","evidence":[` + ev + `]}`
	for name, claims := range map[string]string{
		"null":             "null",
		"empty":            "[]",
		"seven":            "[" + strings.Repeat(claim+",", 6) + claim + "]",
		"missing text":     `[{"text":"8ms","evidence":[` + ev + `]}]`,
		"blank text":       `[{"text":"  ","evidence":[` + ev + `]}]`,
		"no evidence":      `[{"text":"80ms","evidence":[]}]`,
		"four pieces":      `[{"text":"80ms","evidence":[` + strings.Repeat(ev+",", 3) + ev + `]}]`,
		"blank quote":      `[{"text":"80ms","evidence":[{"source_id":91,"quote":" "}]}]`,
		"fabricated quote": `[{"text":"80ms","evidence":[{"source_id":91,"quote":"8ms"}]}]`,
		"uncited post":     `[{"text":"80ms","evidence":[{"source_id":3,"quote":"重试一次"}]}]`,
	} {
		t.Run(name, func(t *testing.T) {
			content := strings.TrimSuffix(legacy, "}") + `,"claims":` + claims + "}"
			if got, err := verify(content, candidates); !errors.Is(err, errInvalid) || got.EvidenceStatus != "" {
				t.Fatalf("malformed anchors accepted: %+v err=%v", got, err)
			}
		})
	}
}

func TestAnchorsSelectedPosts(t *testing.T) {
	for _, tc := range []struct {
		ids, reply string
		want       int
	}{
		{"[1,2,3,4]", "", 400},
		{"[-1]", "", 400},
		{"[0]", "", 400},
		{"[1,1]", "", 422},
		{"[91,3,999]", "", 422},
		{"[91,3]", strings.Replace(anchoredReply, `"source_id":3`, `"source_id":91`, 1), 502},
		{"[91,3]", anchoredReply, 200},
	} {
		var replies []message
		if tc.reply != "" {
			replies = []message{{Content: tc.reply}}
		}
		h := scripted(t, replies, func(_ int, payload []byte) {
			var req struct{ Messages []message }
			if json.Unmarshal(payload, &req) != nil || len(req.Messages) != 2 ||
				req.Messages[1].Content != `{"posts":[{"body":"延迟为80ms","id":91,"mine":true},{"body":"重试一次","id":3,"mine":false}],"topic":"延迟"}` {
				t.Fatal("expected only ordered public data and topic")
			}
		})
		h.db = &fixtureDB{posts: reviewPosts(), query: func(sql string, args []any) {
			if tc.want == 400 || tc.ids == "[1,1]" || !strings.Contains(sql, "order by array_position") {
				t.Fatalf("unexpected lookup for %s", tc.ids)
			}
			if ids, _ := json.Marshal(args[1]); string(ids) != tc.ids {
				t.Fatal("source order changed")
			}
		}}
		rec := httptest.NewRecorder()
		h.Suggest(rec, httptest.NewRequest("POST", "/ideas", strings.NewReader(`{"topic":"延迟","source_ids":`+tc.ids+`}`)))
		if rec.Code != tc.want {
			t.Fatalf("%s: got %d, want %d", tc.ids, rec.Code, tc.want)
		}
		if tc.want == 200 && (!strings.Contains(rec.Body.String(), `"evidence_status":"anchored"`) ||
			!strings.Contains(rec.Body.String(), `"handle":"secret_handle"`)) {
			t.Fatal("missing anchors or legacy source fields")
		}
	}
}
