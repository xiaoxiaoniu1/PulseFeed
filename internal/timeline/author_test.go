package timeline

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

// broadcastDB has one author followed by users 1 through count.
type broadcastDB struct {
	timelineDB
	count int
	pages int
}

func (db *broadcastDB) QueryRow(context.Context, string, ...any) pgx.Row { return db }

func (db *broadcastDB) Scan(dest ...any) error {
	*dest[0].(*int) = db.count
	return nil
}

func (db *broadcastDB) Query(_ context.Context, _ string, args ...any) (pgx.Rows, error) {
	db.pages++
	rows := &followerRows{last: int64(db.count)}
	if len(args) == 3 { // keyset pagination for a big author
		rows.id = args[1].(int64)
		rows.last = min(rows.last, rows.id+int64(args[2].(int)))
	}
	return rows, nil
}

type followerRows struct {
	pgx.Rows
	id, last int64
}

func (r *followerRows) Close()              {}
func (r *followerRows) Err() error          { return nil }
func (r *followerRows) RawValues() [][]byte { return [][]byte{nil, nil} }
func (r *followerRows) Next() bool {
	r.id++
	return r.id <= r.last
}

func (r *followerRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.id
	if len(dest) == 2 {
		*dest[1].(*int64) = 1 // feed revision for small-author pushes
	}
	return nil
}

// Capture both single commands and every command inside a pipeline.
type broadcastHook struct {
	cmds []redis.Cmder
	err  error
}

func (h *broadcastHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *broadcastHook) ProcessHook(redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		h.cmds = append(h.cmds, cmd)
		return h.err
	}
}

func (h *broadcastHook) ProcessPipelineHook(redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(_ context.Context, cmds []redis.Cmder) error {
		h.cmds = append(h.cmds, cmds...)
		return h.err
	}
}

func TestAuthorBroadcast(t *testing.T) {
	db := &broadcastDB{count: 2500}
	hook := &broadcastHook{}
	rdb := redis.NewClient(&redis.Options{})
	defer rdb.Close()
	rdb.AddHook(hook)
	s := New(nil, rdb, 2500)
	s.db = db
	push := func() {
		t.Helper()
		db.pages = 0
		hook.cmds = nil
		if err := s.Push(t.Context(), 3000, 7); err != nil {
			t.Fatal(err)
		}
	}

	push() // off by default, even at the exact threshold
	if len(hook.cmds) != 2500 {
		t.Fatalf("got %d commands, want 2500", len(hook.cmds))
	}
	for i, cmd := range hook.cmds {
		channel := fmt.Sprintf("pulsefeed:live:%d", (i+1)%16)
		want := fmt.Sprintf(`{"user":%d,"kind":"post","data":{"post_id":7}}`, i+1)
		if cmd.Name() != "publish" || cmd.Args()[1] != channel || string(cmd.Args()[2].([]byte)) != want {
			t.Fatalf("unexpected command for follower %d: %v", i+1, cmd)
		}
	}

	s.SetAuthorBroadcast(true)
	for _, failure := range []error{nil, errors.New("redis unavailable")} {
		hook.err = failure
		push() // a failed hint must not trigger a retry or per-user fallback
		if db.pages != 0 || len(hook.cmds) != 1 {
			t.Fatalf("broadcast read %d follower pages and ran %d commands", db.pages, len(hook.cmds))
		}
		cmd := hook.cmds[0]
		if cmd.Name() != "publish" || cmd.Args()[1] != "pulsefeed:live:authors:v1" ||
			string(cmd.Args()[2].([]byte)) != `{"author":3000,"post_id":7}` {
			t.Fatalf("unexpected broadcast %v", cmd)
		}
	}

	hook.err = nil
	db.count = 1
	push() // small authors still write the timeline and publish on the user shard
	cmds := hook.cmds
	if len(cmds) != 3 || cmds[0].Name() != "script" || cmds[1].Name() != "evalsha" ||
		cmds[2].Name() != "publish" || cmds[2].Args()[1] != "pulsefeed:live:1" {
		t.Fatalf("unexpected small-author push %v", cmds)
	}

	s.SetAuthorBroadcast(false)
	db.count = 2500
	push()
	if len(hook.cmds) != 2500 {
		t.Fatalf("got %d commands after disabling broadcasts, want 2500", len(hook.cmds))
	}
}
