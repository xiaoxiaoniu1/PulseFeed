package ideas

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestRetrievalPinnedAgent(t *testing.T) {
	replies := []message{
		tool("a", toolName, `{"query":"延迟"}`),
		tool("b", toolName, `{"query":"重试"}`),
		{Content: anchoredReply},
	}
	h := scripted(t, replies, func(n int, payload []byte) {
		var req struct {
			Messages []message
			Choice   string `json:"tool_choice"`
		}
		if json.Unmarshal(payload, &req) != nil || len(req.Messages) != 2+2*n || strings.Contains(string(payload), "handle") {
			t.Fatal("invalid or non-public conversation")
		}
		if req.Messages[1].Content != `{"pinned_posts":[{"body":"延迟为80ms","id":91,"mine":true}],"topic":"延迟"}` ||
			(n == 0 && req.Choice != "required") {
			t.Fatal("expected pinned post and mandatory first search")
		}
		if n > 0 {
			last := req.Messages[len(req.Messages)-1]
			want := []string{"", `[{"body":"重试一次","id":3,"mine":false}]`, "[]"}
			if last.Role != "tool" || last.CallID != replies[n-1].Calls[0].ID || last.Content != want[n] {
				t.Fatalf("round %d: unexpected incremental tool result %+v", n, last)
			}
		}
	})
	posts := reviewPosts()
	calls := 0
	db := &fixtureDB{posts: posts[:1]}
	db.query = func(sql string, args []any) {
		calls++
		if calls == 1 {
			if !slices.Equal(args[1].([]int64), []int64{91}) {
				t.Fatal("wrong initial lookup")
			}
		} else {
			db.posts = []source{posts[0], posts[1], posts[1]}
		}
	}
	h.db = db
	rec := httptest.NewRecorder()
	h.Suggest(rec, httptest.NewRequest("POST", "/ideas", strings.NewReader(`{"topic":"延迟","mode":"agent","source_ids":[91]}`)))
	if calls != 3 || rec.Code != 200 || !strings.Contains(rec.Body.String(), `"evidence_status":"anchored"`) {
		t.Fatalf("queries=%d response=%d %s", calls, rec.Code, rec.Body)
	}
}

func TestRetrievalStop(t *testing.T) {
	first := tool("a", toolName, `{"query":"Redis  热点"}`)
	repeated := tool("b", toolName, `{"query":" REDIS\t热点 "}`)
	alternate := tool("c", toolName, `{"query":"缓存"}`)
	final := message{Content: `{"body":"缓存","reason":"热点","source_ids":[91]}`}
	for _, tc := range []struct {
		name     string
		replies  []message
		pinned   []source
		searches int
		want     error
	}{
		{"empty twice", []message{first, alternate}, nil, 2, errNoSources},
		{"empty repeated", []message{first, repeated}, nil, 1, errNoSources},
		{"pinned repeated", []message{first, repeated, final}, reviewPosts()[:1], 1, nil},
		{"pinned empty searches", []message{first, alternate, final}, reviewPosts()[:1], 2, nil},
		{"pinned still requires search", []message{final}, reviewPosts()[:1], 0, errInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := run{Handler: scripted(t, tc.replies, func(n int, payload []byte) {
				if n == 2 {
					var req struct{ Messages []message }
					if json.Unmarshal(payload, &req) != nil || len(req.Messages) != 6 ||
						req.Messages[5].Content != "[]" || req.Messages[5].CallID != tc.replies[1].Calls[0].ID {
						t.Fatal("missing empty tool reply")
					}
				}
			})}
			count := 0
			_, err := r.agent(t.Context(), "缓存", tc.pinned, func(context.Context, string) ([]source, error) {
				count++
				return nil, nil
			})
			if !errors.Is(err, tc.want) || count != tc.searches || r.calls != len(tc.replies) {
				t.Fatalf("err=%v calls=%d searches=%d", err, r.calls, count)
			}
		})
	}
}

func TestRetrievalSQL(t *testing.T) {
	for _, tc := range []struct {
		query, bound string
		terms        []string
		short        bool
	}{
		{"幂等", "幂等", nil, true},
		{"Go", "Go", nil, true},
		{"Redis", "Redis", nil, false},
		{"go %_", `go \%\_`, nil, false},
		{`中文\路径`, `中文\\路径`, nil, false},
		{"Redis 热点", "Redis 热点", []string{"Redis", "热点"}, false},
		{"Go's  热点 索引", "Go's  热点 索引", []string{"Go's", "热点", "索引"}, false},
		{"a b c d", "a b c d", nil, false},
	} {
		t.Run(tc.query, func(t *testing.T) {
			h := Handler{db: &fixtureDB{query: func(sql string, args []any) {
				if !strings.Contains(sql, "from follows where follower_id = $1") ||
					!strings.Contains(sql, "where user_id = a.id order by id desc limit 50") ||
					!strings.HasSuffix(sql, "p.id desc limit 4") || strings.Contains(sql, tc.query) || args[1] != tc.bound {
					t.Fatalf("unexpected scope or binding: %s %v", sql, args)
				}
				switch {
				case tc.short:
					if !strings.Contains(sql, "select id, body") || !strings.Contains(sql, "strpos(") || strings.Contains(sql, " like ") {
						t.Fatal("expected bounded short-word scan")
					}
				case tc.terms != nil:
					if len(args) != 3 || !slices.Equal(args[2].([]string), tc.terms) ||
						!strings.Contains(sql, "where not exists") || !strings.Contains(sql, "order by (strpos(") {
						t.Fatal("expected all terms with phrase priority")
					}
				default:
					if !strings.Contains(sql, " like ") || len(args) != 2 {
						t.Fatal("expected one literal pattern")
					}
				}
			}}}
			if _, err := h.search(t.Context(), tc.query); err != nil {
				t.Fatal(err)
			}
		})
	}
}
