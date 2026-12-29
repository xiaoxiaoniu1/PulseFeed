# PulseFeed Architecture & Engineering Contract (`AGENTS.md`)

## 1. Module Boundaries & Prohibited Dependencies

- `cmd/api`: HTTP routing (`Gin` + `net/http` `HandlerFunc` via `route()`), rate-limiter wiring, OpenTelemetry spans, graceful shutdown. Global `http.Server.WriteTimeout` is `10s`.
- `cmd/worker`: PostgreSQL `jobs` queue runner, RabbitMQ `outbox` relay/consumer, `likes.FoldEvery`, periodic pruning, optional big-account live broadcast flag.
- `internal/ideas`: **Zero-write AI Studio service**.
  - **PROHIBITED**: `internal/ideas` MUST NEVER import or invoke `internal/drafts` write methods, `posts.Insert`, `jobs.Enqueue`, `notify`, or `outbox`, and MUST NEVER execute `INSERT`, `UPDATE`, `DELETE`, or `TRUNCATE` SQL statements.
  - **PRIVACY RED LINE**: Upstream LLM payloads MUST NEVER include user handles, bearer tokens, user IDs, draft IDs, internal draft versions, or any unconsented private draft rows (`publicData` sends only `id`, `body`, `mine`).
- `internal/drafts`: Private draft CRUD, optimistic locking (`version`), and atomic `SELECT ... FOR UPDATE` + `CheckSession` + `posts.Insert` publication receipt transaction. **Do NOT make remote HTTP/LLM calls inside database transactions.**
- `internal/live` & `internal/timeline`:
  - Existing 16-shard user channel protocol (`pulsefeed:live:0..15` and `got.Count == shards` -> `h.Reset()`) MUST remain 100% intact for private like notifications and small-author post events.
  - Optional big-account broadcast (`pulsefeed:live:authors:v1`) MUST use a dedicated Redis Pub/Sub subscription and NEVER perform database or network I/O while holding `Hub.mu`.
- `web/`: React 19 + TypeScript + TanStack Query + React Router. Existing `Studio.test.tsx` button labels, text snippets, and mock `fetch` call sequences MUST remain 100% backward-compatible.

## 2. PulseFeed V7 API & Serialization Contracts

### 2.1 `POST /ideas` (Backward-Compatible Multi-Post Synthesis & Claim Anchors)
- **Request JSON**:
  - `topic` (`string`, trimmed 1..120 runes, required)
  - `mode` (`"" | "direct" | "agent"`, optional; omitted defaults to `"direct"`)
  - `source_ids` (`[]int64`, optional, 0..3 distinct positive public post IDs).
    - If omitted/empty: exact legacy behavior (`direct` uses `recent()`, `agent` searches followed+self recent 50 posts).
    - If provided (`1..3` distinct IDs): loads those public posts from `posts` (`Mine = (user_id == caller)`). If any ID does not exist or duplicates exist, return `422 Unprocessable Entity`.
    - In `direct` mode with `source_ids`: synthesizes directly across those exact selected posts.
    - In `agent` mode with `source_ids`: seeds `candidates` with those selected posts upfront (included in initial prompt context as `pinned_posts`) and still executes `1..2` `search_public_posts` tool rounds to gather complementary/contrasting followed-author posts (deduplicated by post ID).
- **Response JSON (`200 OK`)**:
  - Legacy fields preserved: `body` (`string`, 1..280 runes), `reason` (`string`, 1..500 runes), `sources` (`[]source` with `id`, `handle`, `body`).
  - Additive V7 fields:
    - `evidence_status`: `"anchored"` when model supplied valid `claims`, or `"sources_only"` when model returned legacy format without `claims`.
    - `claims` (`[]Claim`, omitted or empty slice when `sources_only`): each `Claim` has `text` (`string`, exact non-empty substring of `body`) and `evidence` (`[]Evidence`, 1..3 items each with `source_id` in cited `sources` and `quote` as an exact non-empty substring of that source's `body`).
  - If the model supplies `claims` containing a fabricated `quote`, a `claim.text` absent from `body`, or a `source_id` outside cited candidates, reject with `502 Bad Gateway` (`errInvalid`) — never silently downgrade malformed anchors.

### 2.2 `POST /ideas/verify` (Stateless Post-Edit Semantic Verification)
- **Request JSON**:
  - `draft_id` (`*int64`, optional; omitted/null for unsaved new drafts)
  - `version` (`*int32`, optional; required iff `draft_id != nil`, must be `>= 1`)
  - `body` (`string`, 1..280 runes, no NUL)
  - `source_ids` (`[]int64`, 1..3 distinct existing public post IDs)
  - `content_hash` (`string`, lowercase hex SHA-256 of `UTF8(body) + "\x00" + ASCII(join(source_ids, ","))`, using exact `body` without trimming and exact `source_ids` order)
  - `consent` (`bool`, must be `true`; otherwise `400 Bad Request`)
- **Validation & Concurrency Order**:
  1. If AI is unconfigured -> `503`. Validate inputs, `consent == true`, distinct `1..3` `source_ids`, and recompute `content_hash` (`400` on mismatch).
  2. If `draft_id != nil`: query `drafts` (no row lock held across HTTP!) to verify ownership (`404` if missing/not owned), `published_post_id IS NULL` (`409` if published), and `version == *in.Version` (`409` if stale).
  3. Load `source_ids` from `posts` (`422` if any post ID is missing). Only `id`, `body`, `mine` (`user_id == caller`) are sent to the model.
  4. Execute **at most 1** tool-free LLM completion (`8s` context timeout) returning structured JSON claim verdicts (`supported` | `contradicted` | `insufficient` | `not_checkable`), validating every returned `source_id` against `source_ids` and any returned `quote` as an exact substring of that source's `body`.
  5. If `draft_id != nil`, re-verify `drafts` still exists for caller with `published_post_id IS NULL` and `version == *in.Version` (`409` if changed concurrently).
- **Response JSON (`200 OK`)**:
  - `draft_id`, `version`, `content_hash`, `verdict` (`"supported" | "partial" | "contradicted" | "insufficient"`), `claims` (`[{text, status, source_ids, quote, reason}]`).

### 2.3 Database & Test Invariants
- PostgreSQL runtime param `plan_cache_mode=force_generic_plan` MUST NOT be altered.
- Zero schema migrations in V7 (`db/migrations/` unchanged; `testdb.go` and `deploy/drill.py` `2|1|1|1` backup/restore assertions remain untouched).

## 3. Build, Lint & Test Gates

- Offline Go checks:
  - `CGO_ENABLED=0 go build ./...`
  - `go vet ./...`
  - `go test -race -count=1 ./cmd/api ./internal/platform/health ./internal/ideas ./internal/live ./internal/timeline` (offline unit tests)
- Full DB/Redis/RabbitMQ Go suite (packages share `pulsefeed_test`, ALWAYS pass `-p 1`):
  - `go test -race -count=1 -p 1 ./...`
- Frontend (`web/`):
  - `cd web && npm run lint && npm test -- --run && npm run build`
