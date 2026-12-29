package live

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestAuthorPostNobodyOnline(t *testing.T) {
	h := NewHub()
	if users := h.OnlineUsers(); users != nil {
		t.Fatalf("empty hub returned %#v", users)
	}
	lookup := func(context.Context, int64, []int64) ([]int64, error) {
		t.Fatal("queried followers with nobody online")
		return nil, nil
	}
	if err := h.DeliverAuthorPost(t.Context(), lookup, 9, 7); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorPostStreams(t *testing.T) {
	h := NewHub()
	slow := h.Register(1)
	for range buffer {
		h.Deliver(1, like(5))
	}
	phone, laptop, second := h.Register(1), h.Register(1), h.Register(2)
	other := h.Register(17) // same shard as 1, but not a follower
	lookup := func(_ context.Context, author int64, online []int64) ([]int64, error) {
		slices.Sort(online)
		if author != 9 || !slices.Equal(online, []int64{1, 2, 17}) {
			t.Fatalf("looking up author %d among %v", author, online)
		}
		return []int64{1, 2}, nil
	}
	if err := h.DeliverAuthorPost(t.Context(), lookup, 9, 7); err != nil {
		t.Fatal(err)
	}
	for _, stream := range []chan Event{phone, laptop, second} {
		if len(stream) != 1 {
			t.Fatalf("got %d events, want one", len(stream))
		}
		if e := <-stream; e.ID != 0 || e.Kind != "post" || string(e.Data) != `{"post_id":7}` {
			t.Fatalf("unexpected post hint %+v", e)
		}
	}
	h.Unregister(1, slow)
	if len(other) != 0 || h.Dropped() != 1 || h.Open() != 4 {
		t.Fatalf("non-follower got %d, dropped %d, open %d", len(other), h.Dropped(), h.Open())
	}
}

func TestAuthorPostDisconnectDuringLookup(t *testing.T) {
	h := NewHub()
	left, reset := h.Register(1), h.Register(2)
	started, resume := make(chan struct{}), make(chan struct{})
	lookup := func(ctx context.Context, _ int64, online []int64) ([]int64, error) {
		close(started)
		select {
		case <-resume:
			return online, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	done := make(chan error, 1)
	go func() { done <- h.DeliverAuthorPost(t.Context(), lookup, 9, 7) }()
	<-started
	h.Unregister(1, left)
	h.Reset()
	fresh := h.Register(2)
	h.Unregister(2, reset) // the old handler returns after its replacement arrives
	close(resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(left) != 0 || len(reset) != 0 || len(fresh) != 1 || h.Open() != 1 {
		t.Fatal("delivery did not use the current streams")
	}
}

func TestAuthorPostConcurrentStreams(t *testing.T) {
	h := NewHub()
	lookup := func(_ context.Context, _ int64, online []int64) ([]int64, error) {
		return online, nil
	}
	var crowd sync.WaitGroup
	for i := range int64(8) {
		crowd.Go(func() {
			for post := range int64(64) {
				c := h.Register(i + 1)
				if err := h.DeliverAuthorPost(t.Context(), lookup, 9, post+1); err != nil {
					t.Error(err)
				}
				if post%8 == 0 {
					h.Reset()
				}
				h.Unregister(i+1, c)
			}
		})
	}
	crowd.Wait()
	if h.Open() != 0 || h.OnlineUsers() != nil {
		t.Fatal("streams left after concurrent resets and disconnects")
	}
}

func TestAuthorPostBatches(t *testing.T) {
	h := NewHub()
	streams := make([]chan Event, 1001)
	for i := range streams {
		streams[i] = h.Register(int64(i + 1))
	}
	var sizes []int
	var seen []int64
	lookup := batchedFollowers(func(_ context.Context, author int64, batch []int64) ([]int64, error) {
		sizes = append(sizes, len(batch))
		seen = append(seen, batch...)
		var ids []int64
		for _, id := range batch {
			if author == 2000 && id%2 == 1 {
				ids = append(ids, id)
			}
		}
		return ids, nil
	})
	if err := h.DeliverAuthorPost(t.Context(), lookup, 2000, 7); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sizes, []int{500, 500, 1}) {
		t.Fatalf("batch sizes %v", sizes)
	}
	slices.Sort(seen)
	for i, stream := range streams {
		if seen[i] != int64(i+1) {
			t.Fatalf("missing or duplicate candidate at index %d: %d", i, seen[i])
		}
		if got, want := len(stream), (i+1)%2; got != want {
			t.Fatalf("user %d got %d events, want %d", i+1, got, want)
		}
	}
}

func TestAuthorPostLookupTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewHub()
		stream := h.Register(1)
		lookup := func(ctx context.Context, _ int64, online []int64) ([]int64, error) {
			<-ctx.Done()
			return online, ctx.Err()
		}
		start := time.Now()
		err := h.DeliverAuthorPost(t.Context(), lookup, 9, 7)
		if err != context.DeadlineExceeded || time.Since(start) != 3*time.Second || len(stream) != 0 {
			t.Fatalf("timeout after %v, error %v, delivered %d", time.Since(start), err, len(stream))
		}
	})
}

// The subscription keeps reading even with every worker busy and the queue full.
func TestAuthorPostQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewHub()
		stream := h.Register(1)
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		in := make(chan *redis.Message, authorQueueSize+2)
		release := make(chan struct{})
		var calls atomic.Int32
		lookup := func(ctx context.Context, author int64, online []int64) ([]int64, error) {
			if author == 9 {
				return online, nil
			}
			calls.Add(1)
			select {
			case <-release:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		go h.receiveAuthors(ctx, in, lookup)
		in <- &redis.Message{Channel: AuthorChannel, Payload: `{`}
		in <- &redis.Message{Channel: AuthorChannel, Payload: `{"post_id":7}`}
		in <- &redis.Message{Channel: AuthorChannel, Payload: `{"author":9,"post_id":7}`}
		synctest.Wait()
		if calls.Load() != 0 || len(stream) != 1 || string((<-stream).Data) != `{"post_id":7}` {
			t.Fatal("invalid message reached lookup or valid message was lost")
		}
		post := &redis.Message{Channel: AuthorChannel, Payload: `{"author":10,"post_id":8}`}
		for range authorWorkers {
			in <- post
		}
		synctest.Wait()
		for range cap(in) {
			in <- post
		}
		synctest.Wait()
		if calls.Load() != authorWorkers || len(in) != 0 {
			t.Fatalf("%d workers busy, %d unread messages", calls.Load(), len(in))
		}
		close(release)
		synctest.Wait()
		if calls.Load() != authorWorkers+authorQueueSize {
			t.Fatalf("got %d lookups, want %d running and %d queued", calls.Load(), authorWorkers, authorQueueSize)
		}
	})
}
