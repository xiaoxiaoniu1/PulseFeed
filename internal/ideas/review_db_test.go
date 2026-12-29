package ideas

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Exercise the handler's actual pgx scans without writing fixtures to a database.
type fixtureDB struct {
	posts []source
	query func(string, []any)
	draft func(string, []any) draftRow
}

func (db *fixtureDB) Query(_ context.Context, sql string, args ...any) (pgx.Rows, error) {
	if db.query != nil {
		db.query(sql, args)
	}
	return &postRows{posts: db.posts}, nil
}

func (db *fixtureDB) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	return db.draft(sql, args)
}

type postRows struct {
	pgx.Rows
	posts []source
}

func (r *postRows) Next() bool          { return len(r.posts) != 0 }
func (r *postRows) Close()              {}
func (r *postRows) Err() error          { return nil }
func (r *postRows) RawValues() [][]byte { return make([][]byte, 4) }
func (r *postRows) Scan(dst ...any) error {
	p := r.posts[0]
	r.posts = r.posts[1:]
	*dst[0].(*int64), *dst[1].(*string), *dst[2].(*string), *dst[3].(*bool) = p.ID, p.Handle, p.Body, p.Mine
	return nil
}

type draftRow struct {
	version int32
	postID  *int64
	err     error
}

func (row draftRow) Scan(dst ...any) error {
	*dst[0].(*int32), *dst[1].(**int64) = row.version, row.postID
	return row.err
}

func TestVerifyUnitDraftReads(t *testing.T) {
	id, version, postID := int64(90213), int32(4711), int64(95)
	in := sampleReview()
	in.DraftID, in.Version = &id, &version
	current := draftRow{version: version}
	stale := draftRow{version: version + 1}
	published := draftRow{version: version, postID: &postID}
	missing := draftRow{err: pgx.ErrNoRows}
	failure := draftRow{err: errors.New("database unavailable")}
	for _, tc := range []struct {
		name          string
		before, after draftRow
		want          int
		steps         string
	}{
		{"missing or not owned", missing, current, 404, "D"},
		{"stale", stale, current, 409, "D"},
		{"published", published, current, 409, "D"},
		{"read failure", failure, current, 500, "D"},
		{"missing source", current, current, 422, "DP"},
		{"concurrent edit", current, stale, 409, "DPMD"},
		{"concurrent publish", current, published, 409, "DPMD"},
		{"disappeared", current, missing, 409, "DPMD"},
		{"recheck failure", current, failure, 500, "DPMD"},
		{"unchanged", current, current, 200, "DPMD"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var steps string
			row := tc.before
			h := scripted(t, []message{{Content: supportedReview}}, func(_ int, payload []byte) {
				steps += "M"
				checkReviewPayload(t, payload, in)
				row = tc.after
			})
			db := fixtureDB{posts: reviewPosts(),
				draft: func(sql string, args []any) draftRow {
					steps += "D"
					if strings.Join(strings.Fields(sql), " ") != "select version, published_post_id from drafts where id=$1 and user_id=$2" ||
						!slices.Equal(args, []any{id, int64(0)}) {
						t.Fatal("expected an unlocked, owner-scoped metadata read")
					}
					return row
				},
				query: func(sql string, args []any) {
					steps += "P"
					if !strings.Contains(sql, "array_position") || !slices.Equal(args[1].([]int64), in.SourceIDs) {
						t.Fatal("expected public posts in request order")
					}
				},
			}
			if tc.want == 422 {
				db.posts = db.posts[:1]
			}
			h.db = &db
			rec := sendReview(t, h, in)
			if rec.Code != tc.want || steps != tc.steps {
				t.Fatalf("status=%d steps=%s, want %d %s", rec.Code, steps, tc.want, tc.steps)
			}
			var got reviewResult
			if tc.want == 200 && (json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.DraftID == nil || *got.DraftID != id ||
				got.Version == nil || *got.Version != version || got.ContentHash != in.ContentHash) {
				t.Fatal("wrong draft binding")
			}
		})
	}
}
