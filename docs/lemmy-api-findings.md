# Lemmy API v3 and v4 findings

Status of each finding is marked **Confirmed** (from the generated types in
[lemmy-js-client](https://github.com/LemmyNet/lemmy-js-client), which are produced from the
Lemmy server source) or **Unverified** (expected from Lemmy's behavior, but not yet observed on a
real instance). Verify an unverified row against a real instance before depending on it,
then update this file.

## Shapes used by the client

The [v4 upgrade guide](https://join-lemmy.org/docs/contributors/09-api-v4.html)
identifies API v3 with Lemmy 0.19 and API v4 with Lemmy 1.0. The client
probes v4's site endpoint first and falls back to v3 only on HTTP 404 or 405.
It checks the returned version before sending credentials. Versions below 0.19
are not supported.

| Purpose | v3 (0.19) | v4 (1.0+) |
|---|---|---|
| Version | `GET /api/v3/site`, top-level `version` | `GET /api/v4/site`, top-level `version` |
| Login | `POST /api/v3/user/login` | `POST /api/v4/account/auth/login` |
| Follows | `GET /api/v3/site`, `my_user.follows` | `GET /api/v4/account`, `follows` |
| Community | `GET /api/v3/community?name=` | `GET /api/v4/community?name=` |

Both logins accept `username_or_email` and `password`, and return `jwt`.
Authenticated requests use a bearer token. Follows contain `community` objects;
the qualified `name@instance` uses the host of v3's `actor_id` or v4's `ap_id`.
Community lookup returns `community_view.community.id`; both `name` and
`name@instance` are documented by the
[v3 source](https://github.com/LemmyNet/lemmy/blob/0.19.12/crates/api_common/src/community.rs).
See the v3 [site](https://github.com/LemmyNet/lemmy/blob/0.19.12/crates/api_common/src/site.rs),
[login](https://github.com/LemmyNet/lemmy/blob/0.19.12/crates/api_common/src/person.rs),
and [community](https://github.com/LemmyNet/lemmy/blob/0.19.12/crates/db_schema/src/source/community.rs)
types. A public, unauthenticated probe of lemmy.world on 2026-11-20 returned
404 for `/api/v4/site` and version `0.19.21-8-g081ada9cf` from `/api/v3/site`.
The user reported a successful login and community suggestions on their
pre-1.0 instance. The exact version and authenticated error behavior were not
reported and remain to be verified.

## Behavior to confirm on a real instance

The client maps these as follows. Error responses are JSON `{"error": "<code>"}`; the client keeps
only the code, and only if it is lowercase letters, digits and underscores.

| Situation | Expected | Client result | Status |
|---|---|---|---|
| Wrong password | `incorrect_login` (HTTP 400 or 401) | `ErrBadCredentials` | Unverified |
| TOTP-required account | `missing_totp_token` (or `incorrect_totp_token`) | `ErrTwoFactorUnsupported` | Unverified |
| Unverified email, pending registration, banned or deleted account | an error code such as `email_not_verified` or `registration_application_is_pending`, or no `jwt` | `ErrAccountUnusable` | Unverified (exact codes) |
| Unsupported instance | Both site endpoints are absent, or the reported version is unsupported for the selected API | `ErrUnsupportedVersion` | Tested with fake instances |
| Unknown community | 404 or `couldnt_find_community` | `ErrCommunityNotFound` | Unverified |
| Rate limiting | HTTP 429, possibly with `Retry-After` | `RateLimitedError` (delay parsed from `Retry-After` in seconds, else 0) | Unverified. Lemmy 0.19's error type maps everything except an unknown row and a bad login to HTTP 400, so a rate-limit refusal may arrive as `400` with `rate_limit_error`. That is still `needs_review`; it just does not extend the pause beyond the one-hour floor. |
| Expired or invalid token | HTTP 401, or code `not_logged_in` | re-login once, retry once | Unverified |
| Timeout | none; the client gives up after 10 seconds | `ErrUnreachable` | By design |

## Create post

`POST /api/v3/post` and `POST /api/v4/post` take the same JSON for our purposes: `name` (the title),
`community_id`, optional `url` and `body`, and `nsfw`, with the token in the `Authorization: Bearer`
header ([v3 `CreatePost`](https://github.com/LemmyNet/lemmy/blob/0.19.12/crates/api_common/src/post.rs)).
The response is `{"post_view": {"post": {"id": ..., "ap_id": ...}}}`. For a post created on the
account's own instance `ap_id` is the post's page, `{instance}/post/{id}`, so the client returns it as
the post URL and treats a response without a positive `id` and an http(s) `ap_id` as unconfirmed
(`ErrInvalidResponse`, which the scheduler records as `needs_review`).

Confirmed from source only (not yet observed on a real instance): the request and response shapes
above. Unverified: the exact error codes for a locked or private community, a banned user, a missing
permission, an oversized body or an unknown community; the `Retry-After` header on rate limiting;
whether `ap_id` is the right link on a v4 instance. The v3 `CreatePost` has no request id or dedupe
token, so a repeated request would create a second post: the client never retries it. A recent-posts
search could hint that a `needs_review` post "probably already posted", but nothing resolves that
automatically.

## Image upload

The upload contracts differ by API version; do not construct the v3 URL by appending an API-version
prefix:

| Version | Request | Success response | Returned image URL |
|---|---|---|---|
| v3 (0.19) | `POST /pictrs/image`, multipart file field `images[]` | Pictrs `{"files":[{"file":"...","delete_token":"..."}],"msg":"ok"}` | `{instance}/pictrs/image/{file}` |
| v4 (1.0+) | Authenticated `POST /api/v4/image`, multipart file field `image` | `{"image_url":"...","filename":"..."}` | Use `image_url` |

The v3 endpoint and response are documented in the [Lemmy API image docs](https://join-lemmy.org/docs/contributors/04-api.html).
The v4 route, bearer authentication, single-file field, response, and image URL construction are
confirmed in Lemmy's [API routes](https://github.com/LemmyNet/lemmy/blob/main/crates/api/routes/src/lib.rs),
[upload handler](https://github.com/LemmyNet/lemmy/blob/main/crates/routes/src/images/upload.rs),
and [API client types](https://github.com/LemmyNet/lemmy-js-client/blob/main/src/types/UploadImageResponse.ts).
These shapes are source-confirmed but have not been exercised against a real instance.

The legacy Pictrs response contains a deletion token; the client deliberately ignores it. Returned
v4 image URLs must be absolute HTTP(S) URLs on the configured instance. Each upload is one request;
upload failures stop publication before `CreatePost`, while a later failed/ambiguous post call keeps
the existing no-duplicate safeguards. HTTP 413 and responses that explicitly indicate a size limit
are reported as an oversized image. Other recognized Pictrs upload rejections report that the
instance refused the image and may enforce a smaller size limit or disable uploads. The instance's
effective byte limit is not reliably discoverable from the API, so this behavior depends on its
upload response.

## Native scheduling

Lemmy v4 `CreatePost` has a `scheduled_publish_time_at` field. This project deliberately does not
use it (see the roadmap decision); nothing in the research above changes that.
