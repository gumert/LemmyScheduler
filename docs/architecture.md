# Architecture notes

Implementation details that [AGENTS.md](../AGENTS.md) deliberately leaves out. The rules and invariants stay in AGENTS.md; this file explains how they are realized. Update it when the implementation changes.

## Backend layout

Packages sit directly under `backend/`; there is no `internal/` directory because this is a single-module application that nothing else imports.

| Path | Role |
|---|---|
| `cmd/server` | Process entry point. `main.go` runs startup, recovery and shutdown; `store.go` is the database seam; `server.go` the HTTP routes; `background.go` the ownership watcher and scheduler goroutines. |
| `api` | Connect-RPC services (`*_service.go`) and plain HTTP handlers (`*_handler.go`). |
| `db` | PostgreSQL access: `*_store.go` per entity, plus `publisher*.go` for the scheduler-owned connection. |
| `scheduledposts`, `lemmyaccount` | Domain types, rules and store interfaces. No I/O. |
| `scheduler` | The poll loop and its gates. |
| `lemmyclient` | Lemmy HTTP client. |
| `gen` | Generated protobuf and Connect code. |
| `migrations` | Embedded SQL migrations. |

## Post states

A post moves through `draft`, `scheduled`, `paused`, `posting`, `posted`, `needs_review`, `failed`.

| Status | Owner | User may edit | User may delete |
|---|---|---|---|
| `draft`, `scheduled`, `paused` | user | yes | yes |
| `posting` | scheduler | no | no |
| `posted`, `needs_review`, `failed` | scheduler | no | yes |

Scheduler-owned posts are read-only to users except through explicit recovery actions. The rules live in `backend/scheduledposts` (`CanEdit`, `CanDelete`, `CanTransition`, and the bulk eligibility helpers). The frontend mirrors them in `frontend/src/status.ts`; the server is authoritative.

### Recovery actions

`needs_review` and `failed` mean the same thing to the user: a human should look. Two explicit RPCs resolve them, and delete also applies (see the table above):

- `MarkScheduledPostPosted` moves the post to `posted` (optionally with the Lemmy URL the user supplies) without calling Lemmy.
- `RescheduleScheduledPost` moves it back to `scheduled` at a future time. The scheduler then applies every gate to it like any other scheduled post, so the global pause, minimum gap and single-publisher rules still hold. There is deliberately no missed-window bypass.

Both are guarded by status inside the SQL write (`db/post_recovery.go`), return `FAILED_PRECONDITION` for other statuses, and are never triggered automatically. The UI asks for confirmation and warns that an earlier request may still have created a post on Lemmy. `ListPostAttempts` returns the read-only `post_attempts` history (newest first, at most 100) with the scheduler's fixed, secret-free messages.

`GetAccountStatus` reports `queue_paused_until` and `auth_failed`. `ResumeQueue` clears the persisted pause, and refuses while `auth_failed` is set, because the account has to be saved again first.

Database statements that change user-facing rows carry a status guard (`WHERE status IN (...)`), so a row the scheduler is claiming can't be changed or deleted by a concurrent user request.

The backend holds a session-level PostgreSQL advisory lock on a dedicated connection before recovery or serving. Recovery changes every `posting` row to `needs_review`, closes its open attempt, and pauses the queue in one transaction. Claims and finalization use the same lock-holding connection; a lost connection stops the server rather than reconnecting as owner. Claims create one `started` `post_attempts` audit row before any publish-time work. Failure or interruption is never automatically retried.

Migration 0005 makes URL and title image mutually exclusive and adds persistent account health, pause, and generation state. The [README database section](../README.md#local-database) documents the offline legacy-conflict check and deliberate recovery after a dirty migration.

## Lemmy client and account

- The client lives in `backend/lemmyclient`. It supports API v3 (Lemmy 0.19) and v4 (Lemmy 1.0+), uses only the standard library, never follows redirects, and gives every call a timeout. It uploads images to the version-specific endpoint and never retries a create-post request.
- Add an endpoint only when a feature needs it. No generic wrapper and no generated client.
- The session token is held in memory only. The client logs in lazily and, for GET calls, logs in again once and retries once on a 401. `CreatePost` never retries: a repeated request could post twice.
- The single account is stored in the `lemmy_account` table behind `lemmyaccount.Store`. The password is stored in plain text by design and is write-only: no RPC, log line or error message contains it or a token.
- Each account save increments its generation. Lazy login results update only the generation they started with, and transient failures do not clear a known authentication failure. The persistent queue pause is independent of credential replacement.
- API findings are in [lemmy-api-findings.md](lemmy-api-findings.md).

## Scheduler

`backend/scheduler` is one goroutine, started in `run()` after publisher ownership and recovery succeed. Every 30 seconds it reads the overdue `scheduled` posts and, for the oldest, applies these gates in order, all before `ClaimDue`:

1. The account must be configured, not `auth_failed`, and not paused (`queue_paused_until`).
2. Missed window: if the posting window has closed since the oldest overdue post fell due, the whole schedule (every `scheduled` or `paused` post at or after it) moves forward by the smallest whole number of days, counted in the window's zone, that puts it in the future. The shift is one statement, is logged as a warning, and the tick ends, so repeated misses collapse into one shift and a backlog never bursts. The default window is unrestricted and never closes.
3. The current time must be inside the window (`POSTING_WINDOW_START`, `POSTING_WINDOW_END`, `POSTING_WINDOW_TZ`, wall clock in that zone).
4. At least 10 minutes (`MinGap`) since the latest `post_attempts.finished_at`, read from the database so a restart cannot shorten it.

Then it claims one post and publishes from the claimed row only: it resolves the community, uploads each distinct referenced image, replaces body-image tokens with the returned URLs, and sends exactly one create-post request. A title image becomes the post URL. Only a response with a post id and URL is `posted`; every other outcome is `needs_review` with fixed, secret-free text, and a 429 extends the queue pause to `Retry-After`. A failed upload stops before post creation; uploads may be orphaned, but the post itself is never retried automatically. The one tick interval also paces a backlog: posts drain no faster than one per gap, rounded up to the tick.

Shutdown: cancelling the loop's stop context lets an in-flight attempt finish and be recorded. Losing publisher ownership cancels the attempt without recording it; the next owner's startup recovery marks it `needs_review`.

`SCHEDULER_DRY_RUN=true` evaluates and logs every gate but performs no writes and no Lemmy calls, and reports community resolution as unknown.

The loop records an in-memory heartbeat on every tick, returned as `last_scheduler_tick_at` in `GetAccountStatus`. It is not persisted, so after a restart it is unset until the loop ticks again.

### Reading the scheduler

For a human new to this code. Read in this order:

1. [`scheduler.go`](../backend/scheduler/scheduler.go): `Tick` is the whole decision flow, top to bottom, in the gate order above. `publish` is the only code that talks to Lemmy. `describe` turns errors into fixed, secret-free text.
2. [`window.go`](../backend/scheduler/window.go) and [`config.go`](../backend/scheduler/config.go): the posting window and its environment variables. Pure functions, no I/O.
3. [`db/publisher_queries.go`](../backend/db/publisher_queries.go) and `db/publisher.go`: the queries behind `Store`. `ClaimDue` and `FinalizeAttempt` hold the claim-before-publish guarantee.
4. [`lemmyclient/client.go`](../backend/lemmyclient/client.go): `CreatePost` sends one request and never retries.
5. [`cmd/server/main.go`](../backend/cmd/server/main.go): `run()` wires everything together and owns startup, recovery and shutdown; `background.go` holds the goroutines it starts.

Who owns what: the scheduler decides, the store persists and enforces claims, the client talks HTTP, and `main.go` connects them. The scheduler never touches SQL or HTTP directly.

Why the scheduler declares three small interfaces (`Store`, `Accounts`, `Lemmy`): they are the only seams where a test needs to inject a fault, such as a failure after the claim, a 429, or a cancel mid-request. A real Postgres or `httptest` server cannot do that on demand, and the safety tests depend on it. Elsewhere, prefer real dependencies (the Postgres tests gated on `TEST_DATABASE_URL`, `httptest` servers) and add an interface only when a test cannot otherwise force the case.

## Health header

`frontend/src/components/health-header.tsx` sits in the root layout, so every page shows it. It polls `GetAccountStatus` and a small `ListScheduledPosts` for `needs_review`/`failed` every 30 seconds (and on `requestHealthRefresh()`), and shows an alert for failed auth (linking to Settings), an active queue pause (with a Resume queue button), posts that need a look, and a failing status check. The alert selection is the pure `healthAlerts` in `frontend/src/health.ts`.

## Images

User-uploaded images are stored as `bytea` in their own table, capped in size, and kept out of list queries. They are uploaded to Lemmy only immediately before posting, never at draft time. The local bytes remain after successful publishing so History can continue serving previews. Previews are served by ordinary HTTP routes, not Connect RPCs.

## API and generated code

The API is declared in protobuf under `proto/` and served with Connect-RPC. Generated Go (`backend/gen`) and TypeScript (`frontend/src/gen`) code is committed and produced by `just generate`; `just generate-check` fails on drift.

## Database

- Lists use keyset pagination (a sort key plus `id`, opaque page token), not offset, so they stay fast as history grows.
- Migrations live in `backend/migrations/` and are applied by the backend at startup. A test enforces that every `up` has a `down`.

## Frontend

- Plain CSS in `frontend/app/globals.css`; no UI kit or CSS framework.
- `frontend/src/api/client.ts` is the only module that builds API URLs. The browser uses the same-origin `/api` path; `frontend/app/api/[...path]/route.ts` forwards API and image requests to the server-side `BACKEND_URL` at runtime.
- Logic lives in pure helpers under `frontend/src/` and is tested with Vitest (`just frontend-test`). Components are thin and not unit tested.
- Times are shown in the user's local zone with the zone name; UTC is sent to the API.
- Next.js generates `frontend/AGENTS.md` when the dev server runs. It is disabled with `agentRules: false` in `next.config.ts`, so AGENTS.md at the root stays the single source of agent guidance.
