package live

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

const AuthorChannel = "pulsefeed:live:authors:v1"

const (
	authorWorkers   = 4
	authorQueueSize = 256
)

// AuthorPost announces one post to all servers, each of which finds its own readers.
type AuthorPost struct {
	Author int64 `json:"author"`
	PostID int64 `json:"post_id"`
}

func PublishAuthorPost(ctx context.Context, rdb redis.Cmdable, author, postID int64) error {
	b, err := json.Marshal(AuthorPost{Author: author, PostID: postID})
	if err != nil {
		return err
	}
	return rdb.Publish(ctx, AuthorChannel, b).Err()
}

// FollowerLookup returns the candidates who follow author.
type FollowerLookup func(ctx context.Context, author int64, candidates []int64) ([]int64, error)

func PostgresFollowers(db *pgxpool.Pool) FollowerLookup {
	return batchedFollowers(func(ctx context.Context, author int64, candidates []int64) ([]int64, error) {
		rows, _ := db.Query(ctx, `
			select follower_id from follows
			where followee_id = $1 and follower_id = any($2::bigint[])`, author, candidates)
		return pgx.CollectRows(rows, pgx.RowTo[int64])
	})
}

func batchedFollowers(lookup FollowerLookup) FollowerLookup {
	return func(ctx context.Context, author int64, candidates []int64) ([]int64, error) {
		var followers []int64
		for batch := range slices.Chunk(candidates, 500) {
			ids, err := lookup(ctx, author, batch)
			if err != nil {
				return nil, err
			}
			followers = append(followers, ids...)
		}
		return followers, nil
	}
}

// DeliverAuthorPost looks up followers outside the lock. Deliver checks which
// streams are still open when the lookup finishes.
func (h *Hub) DeliverAuthorPost(ctx context.Context, lookup FollowerLookup, author, postID int64) error {
	online := h.OnlineUsers()
	if len(online) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	followers, err := lookup(ctx, author, online)
	if err != nil {
		return err
	}
	event := Event{Kind: "post", Data: fmt.Appendf(nil, `{"post_id":%d}`, postID)}
	for _, user := range followers {
		h.Deliver(user, event)
	}
	return nil
}

// SubscribeAuthors listens separately from the user shards. Reconnecting here
// never resets streams: a missed post hint is recovered on the next feed read.
func (h *Hub) SubscribeAuthors(ctx context.Context, rdb *redis.Client, lookup FollowerLookup) {
	sub := rdb.Subscribe(ctx, AuthorChannel)
	defer sub.Close()
	h.receiveAuthors(ctx, sub.Channel(), lookup)
}

func (h *Hub) receiveAuthors(ctx context.Context, in <-chan *redis.Message, lookup FollowerLookup) {
	ctx, cancel := context.WithCancel(ctx)
	posts := make(chan AuthorPost, authorQueueSize)
	var workers sync.WaitGroup
	for range authorWorkers {
		workers.Go(func() {
			for p := range posts {
				if ctx.Err() != nil {
					return
				}
				if err := h.DeliverAuthorPost(ctx, lookup, p.Author, p.PostID); err != nil && ctx.Err() == nil {
					slog.Warn("failed to deliver author post", "author", p.Author, "post_id", p.PostID, "err", err)
				}
			}
		})
	}
	defer func() {
		cancel()
		close(posts)
		workers.Wait()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-in:
			if !ok {
				return
			}
			var p AuthorPost
			if err := json.Unmarshal([]byte(msg.Payload), &p); err != nil {
				slog.Warn("failed to decode author post", "err", err)
				continue
			}
			if p.Author <= 0 || p.PostID <= 0 {
				slog.Warn("invalid author post", "author", p.Author, "post_id", p.PostID)
				continue
			}
			select {
			case posts <- p:
			default:
				slog.Warn("author post queue full", "author", p.Author, "post_id", p.PostID)
			}
		}
	}
}
