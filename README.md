# LemmyScheduler

LemmyScheduler is a locally hosted application for preparing content and publishing it to Lemmy at a scheduled time. It is intended for people who have content ready but cannot reliably post during high-engagement windows.

## Stack

- `backend/`: Go HTTP service.
- `frontend/`: Next.js web application using pnpm.
- `Tiltfile`: local orchestration for the two services.
- `flake.nix`: reproducible Nix development shell.
- Deployment target: a container running on a Synology NAS.
- [docs/deployment.md](docs/deployment.md): manual deployment to the Synology DS418.

## Getting started

Install [Nix](https://nixos.org/download) (with flakes enabled) and [direnv](https://direnv.net/) (`brew install direnv`), then from the repo root:

```sh
direnv allow
tilt up
```

`direnv allow` loads the project's Nix dev shell automatically (see [.envrc](.envrc)). Without direnv, run `nix develop` manually instead before using `tilt`, `just`, `go`, or `pnpm`.

`tilt up` starts PostgreSQL, the backend and the frontend, and opens a local web UI you can use to reach them.

For the first manual deployment to the Synology DS418, see [docs/deployment.md](docs/deployment.md).

## Local database

`tilt up` runs PostgreSQL 17 from the Nix shell (not a container) on `127.0.0.1:5433`, and creates the `lemmyscheduler` database.

- Connection string: `postgres://lemmyscheduler@127.0.0.1:5433/lemmyscheduler?sslmode=disable`
- Port `5433` avoids clashing with a Postgres already running on the default port `5432`.
- Data is kept in `target/postgres/` (git-ignored). Set `POSTGRES_DATA_DIR` to use another directory.
- Authentication is `trust` and the server listens on loopback only, so there is no password to manage. Do not expose this instance beyond your machine.
- The major version is pinned in [flake.nix](flake.nix). A data directory only opens with the version that created it, so changing the pin needs `pg_upgrade` or a reset.
- The backend applies the migrations in `backend/migrations/` (embedded in the binary) at startup, so the same path runs locally and when deployed. A failed or dirty migration stops the backend with an error; it never forces a version.
- Before upgrading to scheduler safety migration 0005, stop all backend instances and check for legacy posts that have both a URL and title image:

  ```sql
  SELECT id FROM scheduled_posts WHERE url <> '' AND title_image_id IS NOT NULL ORDER BY id;
  ```

  Deliberately keep one field per listed row before retrying: set `title_image_id = NULL` to keep its URL, or set `url = ''` to keep its title image. Do not remove either field automatically; migration 0005 installs a validated database constraint and fails if any conflict remains.
- If migration 0005 fails, keep every server stopped. Inspect `schema_migrations`, confirm version 5 is dirty, and verify its transaction rolled back completely (no `post_attempts` table, account-state columns, or URL/title-image constraint). Repair each conflicting row as above, then deliberately restore version 4 with the supported golang-migrate CLI: `migrate -path backend/migrations -database "$DATABASE_URL" force 4`. Only then restart the backend to retry the migration. Never force a version without verifying the rollback and never let a server run against a partially upgraded schema.
- A scheduled post receives at most one automatic publish attempt. Interrupted or unsuccessful attempts end in `needs_review`; inspect the post and its attempt history before any manual recovery.
- To reset the database, stop `tilt up` with Ctrl-C and run `rm -rf target/postgres`.
- `just tilt-check` (part of `just check`) uses a temporary data directory, and needs ports 8080, 3000 and 5433 free.
- PostgreSQL-backed tests (scheduled posts, Lemmy account) create and drop a unique schema. Run them with `TEST_DATABASE_URL=postgres://lemmyscheduler@127.0.0.1:5433/lemmyscheduler?sslmode=disable just test-db` while a local database is available.

## Lemmy account

Open **Settings** in the inbox and enter your instance URL, username and password. The instance must run Lemmy 0.19 or newer (API v3 or v4), and the account must not use two-factor authentication. Saving logs in first, and a failure leaves the stored account untouched. The password is stored in plain text in the database, is never shown again, and must be re-entered on every save. The post form then suggests the communities the account follows, showing each community's name and instance. Findings about the Lemmy API are in [docs/lemmy-api-findings.md](docs/lemmy-api-findings.md).

Then install the git hooks once per clone:

```sh
just install-hooks
```

They run fast local checks on each commit and refuse commits to `main`. See [docs/pre-commit-runbook.md](docs/pre-commit-runbook.md).

## Generating the API

The API is declared in protobuf under `proto/` and served with
[Connect](https://connectrpc.com). Generated Go (`backend/gen`) and
TypeScript (`frontend/src/gen`) code is committed. After changing a `.proto`
file, run `just generate` and commit the result. `just check` (and the
pre-commit hook) runs `just proto-lint` and `just generate-check`, which fail if
the committed code is out of date. The plugins come from the Nix shell, so
generation works offline. Do not hand-edit generated files.

## Configuration

| Variable | Used by | Default | Purpose |
| --- | --- | --- | --- |
| `LISTEN_ADDR` | backend | `:8080` | Address the backend listens on. |
| `DATABASE_URL` | backend | none (required) | `postgres://` URL of the database. The backend exits at startup if it is unset, then applies any pending migrations before it listens. A deployed URL should use `sslmode=require` or stricter. |
| `CORS_ALLOWED_ORIGIN` | backend | `http://localhost:3000` | The single browser origin allowed for direct cross-origin API calls. Only an exact match is echoed back (never `*`), and preflights from other origins get a 403. The same-origin frontend proxy does not rely on CORS; CORS is not authentication. |
| `POSTING_WINDOW_START` | backend | `00:00` | Start of the daily window in which posts are published, as `HH:MM` wall-clock time in `POSTING_WINDOW_TZ`. The window may wrap past midnight. |
| `POSTING_WINDOW_END` | backend | `24:00` | End of the daily window (`HH:MM`, or `24:00`). The default `00:00`-`24:00` is unrestricted. If a post's window passes without it being published, the whole schedule shifts by whole days instead of posting the backlog. |
| `POSTING_WINDOW_TZ` | backend | `UTC` | IANA zone name (for example `Europe/Paris`) the window is expressed in. The server's local zone is never used. |
| `SCHEDULER_DRY_RUN` | backend | `false` | When `true`, the scheduler logs what it would do each tick but writes nothing and never calls Lemmy. |
| `BACKEND_URL` | frontend server | none (required) | HTTP(S) origin of the backend used by the same-origin `/api` proxy. Set to `http://localhost:8080` by Tilt and `http://backend:8080` by Compose. It is read at runtime and is not exposed to the browser. |

The browser sends API and image requests to the frontend's same-origin `/api`
path. A Next.js Route Handler forwards them to `BACKEND_URL` at request time, so
the same frontend image can run in different environments without a
build-time backend URL.

`tilt up` sets `LISTEN_ADDR`, `DATABASE_URL`, `CORS_ALLOWED_ORIGIN` and
`BACKEND_URL` explicitly and leaves the scheduler settings at their defaults.

## Scheduled-post images

Images are stored locally in PostgreSQL, not uploaded to Lemmy. Each post can
store up to 11 images, each at most 10 MiB, and reference up to 10 distinct
images in its body. A title image may also be used in the body. JPEG, PNG, GIF
and WebP are accepted based on their contents.

- `PUT`, `GET`, `DELETE /scheduled-posts/{id}/title-image` replace, fetch or remove the title image.
- `PUT /scheduled-posts/{id}/title-image/{image_id}` selects an existing image belonging to the post.
- `POST /scheduled-posts/{id}/images` uploads an image; `GET` and `DELETE /scheduled-posts/{id}/images/{image_id}` fetch or remove it. Upload bodies are raw image bytes; successful uploads return JSON metadata with a string `id`.
- Body images are referenced in the post body as `[[image:<image_id>]]`. Saving a post rejects tokens for images the post does not own, and deletes stored images that are no longer referenced (the selected title image is kept). Images can still be deleted explicitly, but not while referenced.
- Removing or replacing a title image keeps its bytes if the body still references it. An image used as the title cannot be deleted through its image endpoint until it is no longer selected.
- Deleting a scheduled post also deletes all of its locally stored images automatically.

The post editor and Lemmy uploads are not implemented yet.

## Contributing

- Keep pull requests small and focused.
- Never commit to `main`. Work on a branch and open a pull request; `main` only accepts rebase merges. Use `git pull --rebase` and `git rebase main` rather than merge commits (`just install-hooks` configures this).
- Develop inside the Nix shell (`direnv allow` or `nix develop`) — don't rely on globally installed Go, Node.js, pnpm, or Tilt. The Nix shell is the single source of truth for tool versions; `flake.lock` pins them.
- Run `just check` before opening a pull request.
- Add or update tests with behavioral changes.
- Treat generated code as disposable: document its source and avoid hand-editing generated files.

## License

This project is distributed under the GNU General Public License v3. See [LICENSE](LICENSE).
