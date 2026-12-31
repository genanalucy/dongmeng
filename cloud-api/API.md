# Cloud API

## Encrypted history sync (optional)

History routes are mounted only when `HISTORY_ENABLED=true`, `HISTORY_ROOT_KEY` (standard base64, high entropy, at least 32 decoded bytes), and positive `HISTORY_KEY_VERSION` are configured. Otherwise existing deployments start normally and these routes return 404.

All owner routes require an access Bearer token. History starts enabled by default: clients create a session only when their first completed face-to-face or solo translation turn completes. Only completed turns are accepted. Requests carry plaintext only inside TLS; the service encrypts payloads and titles with per-user AES-256-GCM before persistence. No plaintext history columns exist.

- `POST /api/v1/history/sync/push`: `{ "operations": [{"operation_id":"uuid","kind":"turn.upsert","session_id":"uuid","turn_id":"uuid","payload":"base64 completed plaintext"}] }`. `session.delete` has no `turn_id`/`payload`; `title.patch` has a base64 title `payload`. A turn is final: an upsert for a turn the server already has changes nothing. At most 100 operations. UUID operation IDs are idempotency keys. Response: `{ "cursors":[1] }`.
- A push is applied as one step and stops at the first operation it cannot apply. Everything before it was applied (after a `5xx` or a lost connection: possibly nothing, or everything), and sending the same `operation_id` again is safe. A `400`, `404` or `409` then also carries `operation_id`, the refused operation: a client that already pulled and still gets the same refusal can drop that one operation and send the rest. A `408 request_timeout` means that the body stopped arriving for ten seconds, or took more than two minutes: send the same operations again. Keep it on `history_limit_exceeded` (nothing new fits until something is deleted) and on any `5xx`.
- `GET /api/v1/history/sync/pull?cursor=0`: fixed 100-item cursor pagination, returning `{ "changes": [...], "next_cursor": 1, "has_more": false }`. The cursor is an opaque non-negative decimal server cursor; clients must use the returned cursor exactly. Cursors have gaps: deleting a session removes its earlier changes, so a device that asks later gets the deletion alone (with `session.deleted_at`) and must drop the whole session on it. Pull returns plaintext payload/title only after service decryption over TLS.
- `DELETE /api/v1/history/sessions/{sessionID}` requires an `Idempotency-Key: <uuid>` and returns `{ "cursor": 1 }`.
- `PATCH /api/v1/history/sessions/{sessionID}/title`: `{ "operation_id":"uuid", "title":"plaintext title" }`, returns `{ "cursor": 1 }`. Server receipt order is LWW authority.

Projects (migration 000021) group sessions and ride the same stream and cursor:

- `project.upsert`: `{"operation_id","kind":"project.upsert","project_id":"uuid","payload":"base64 JSON document"}`. The document (name, colour, default languages; opaque to the server) is sealed like a turn. Last writer by server receipt wins. At most 200 live projects (`409 history_limit_exceeded`).
- `project.delete`: `{"operation_id","kind":"project.delete","project_id":"uuid"}`. Final tombstone: clears the document and every session's assignment; the sessions are kept.
- `session.project`: `{"operation_id","kind":"session.project","session_id":"uuid","project_id":"uuid"}`; omit `project_id` to move the session out.
- An upsert of a deleted project, or a move of/into something deleted, is accepted as a no-op and still recorded, so an offline client learns of the deletion on its next pull instead of being stuck. Moving into a project the server has never seen is `404`, so push a new project before moving sessions into it.
- Pull with `projects=1` to receive them: each change may then carry `project` (`id`, `created_at`, `updated_at`, `deleted_at`, and `payload` while live), project-only changes have no `session`, and every `session` carries `project_id` (null when unassigned). Without `projects=1`, project-only changes are skipped (the cursor still moves past them) and sessions omit `project_id`, so older clients are unaffected.

Session deletion is a final tombstone: it clears encrypted turn/title material and wins over stale offline upserts or title patches. Caps are 1,000 live sessions and 10,000 live turns per user; attempts to add beyond either cap return `409 {"error":"history_limit_exceeded"}` and clients must block future translation until history is deleted. Owner history is strictly account-scoped.

Admins may intentionally read full plaintext user history at `GET /api/v1/admin/users/{userID}/history`. This is the current product decision; each successful read appends `history.read` in `audit_logs` in the same transaction, with only fixed action/target identifiers and no history content or sensitive metadata.

### Cloud copies of recordings (optional)

By product decision conversation audio stays on the phone. These routes exist for a client that opts in to a cloud copy. They are mounted only when `RECORDINGS_ENABLED=true` (see README.md) on top of an enabled history; otherwise they return `404 not_found`. Apply migration `000022_history_recordings` before deploying this version, even with recordings disabled: session and account deletion use its table.

All ids are lowercase canonical UUIDs chosen by the client, and a recording id is unique within its session. Everything is scoped to the caller: another user's recording is `404`, another user's session lists as empty.

| Method | Path | Request / Result |
|---|---|---|
| PUT | `/api/v1/history/sessions/{sessionID}/recordings/{recordingID}` | Raw audio body with `Content-Type: audio/mp4`, `Content-Length`, `X-LiveTrans-Recording-Started-At` (RFC 3339) and `X-LiveTrans-Recording-Duration-Ms` (1 to 604800000). `201` with the recording, or `200` with the stored recording when the same audio was already uploaded under these ids (the metadata of the first upload is kept) |
| GET | `/api/v1/history/sessions/{sessionID}/recordings` | `200 {"recordings":[recording]}`, oldest first; empty for a session without recordings |
| GET | `/api/v1/history/sessions/{sessionID}/recordings/{recordingID}` | `200` with the audio, `Content-Type: audio/mp4` and `Content-Length`; no range requests. A stored file that fails authentication midway ends the connection early, so treat a short body as a failed download |
| DELETE | `/api/v1/history/sessions/{sessionID}/recordings/{recordingID}` | `204`, also when repeated; `404` when it was never stored |

`recording` is `{"recording_id":"uuid","session_id":"uuid","size_bytes":14000000,"duration_ms":3600000,"content_type":"audio/mp4","started_at":"2026-01-02T03:00:00Z","created_at":"2026-01-02T04:00:05Z"}`.

Upload errors: `400 invalid_request` (ids, headers, or a body that broke off or does not match `Content-Length`), `409 conflict` (different audio under the same ids, or the recording or its session was deleted), `409 recording_limit_exceeded` (the user's total would pass `RECORDINGS_USER_MAX_BYTES` or 2,000 recordings; uploads in progress count), `411 length_required`, `413 recording_too_large`, `415 unsupported_media_type` (wrong type, or the body is not an MP4 file). Most refusals are decided from the headers, before the body is read; send `Expect: 100-continue` to avoid uploading audio that will be refused. A transfer is cut after a minute without progress or one hour in total.

- **Sessions.** The session does not have to exist on the server: a recording may have no translated sentence, and history creates a session only with its first completed turn. Uploading does not create one either, so such a session is not in sync pulls.
- **Deletion.** `session.delete` (push or `DELETE`) deletes the session's recordings and is final. It also works for a session the server has never seen, so clients send it for recording-only sessions too. An upload that arrives later, or is still running, gets `409 conflict`; do not retry it. A deleted recording is equally final. Account deletion deletes all recordings.
- **Storage.** Audio is encrypted with AES-256-GCM in 64 KiB chunks under a key derived per user and file from `HISTORY_ROOT_KEY`, in a file named by a server-generated id. Deleted recordings are unreachable at once; their files are removed right afterwards, and a failed removal is retried hourly. A deleted recording leaves only its ids, size and row timestamps.
- There is no admin route for recordings.

### Android JSON contract

Use generated UUIDs for `operation_id`, `session_id`, and `turn_id`. `payload` is standard base64 of UTF-8 completed turn text (or title in a push title patch); pulled `payload` is the same encoding, while a direct title PATCH sends UTF-8 `title`. Treat `deleted_at != null` as terminal, remove local content, and never retry stale content with a new UUID. Persist `next_cursor` only after applying every returned change.

Base URL: `http://127.0.0.1:8080`. All JSON errors are `{ "error": "code", "request_id": "..." }`; every response has `X-Request-ID`. Business responses use `Cache-Control: no-store`. Bearer credentials, refresh tokens, request bodies, query strings and client IPs are excluded from access logs.

### Lost answers

What is safe to send again after a timeout or a dropped connection:

| Request | Sent again |
|---|---|
| `auth/refresh` | the same token is accepted again while its replacement is unused (24 hours); keep the old token until the new pair is stored |
| `history/sync/push`, session delete, title patch | same `operation_id`: no second effect, same cursor |
| `feedback` | same `id`: `201`, filed once |
| `account/preferences` `PUT` | the same values are saved again; with `base_updated_at` it is `409`, and reading shows they are saved |
| `purchases/apple` | applied once: the same transaction again changes nothing and still counts as `applied` |
| `translation-sessions` | creates another session. At the limit of two, an unused grant of the same device is ended before one that carried speech |
| `translation-sessions/{id}/end`, `usage-records` | ending twice is `204`; a second usage report for a session is `409` and changes nothing |
| recording `PUT` | the same bytes under the same ids succeed |
| `auth/email-codes/confirm` | the code is used up: ask for a new one |

A `500 internal_error` is logged with its `request_id` and the kind of failure (for a database error the SQLSTATE and constraint), never with user data. Ask users for the `request_id`.

## Public

| Method | Path | Body | Result |
|---|---|---|---|
| GET | `/api/v1/auth/captcha` | | `200 captcha_id, expires_in=300, tolerance_px=6, challenge{image_base64, image_type="image/jpeg", width=300, height=220}, tile{image_base64, image_type="image/png", width, height, start_x, start_y}`; the slide challenge is generated by `github.com/wenlng/go-captcha/v2` with its companion asset pack: `challenge.image_base64` is a standard-base64 JPEG background hiding the notch, `tile.image_base64` is a standard-base64 transparent PNG puzzle piece. The client drags the tile horizontally from `tile.start_x` and submits the final tile x position in challenge pixels. The hidden target x coordinate is persisted only as a salted answer hash with a 5-minute expiry and at most 5 verification attempts; successful, expired, or exhausted challenges are consumed. Per trusted client IP issue limit returns `429 rate_limited` with `Retry-After` |
| POST | `/api/v1/auth/register` | `username`, `email`, `password`, `captcha_id`, `captcha_x` | `201 user, trial_entitlement, access_token, refresh_token`; on success the formal user, password credential, and fixed 3-day trial are created in one transaction and tokens are issued immediately. `captcha_x` is the required integer final tile position in challenge pixels (`0..300`); it verifies exactly when `\|captcha_x - target\| <= tolerance_px` (6 px). Failures: `400 captcha_failed` (unknown, wrong-coordinate, expired, or exhausted captcha; the attempt is consumed), `409 conflict` (username or email already registered; the captcha stays usable), `429 rate_limited` per trusted client IP register window |
| POST | `/api/v1/auth/login` | `identifier`, `password` | access/refresh token pair. `401 invalid_credentials` for a wrong password and an unknown account alike. Wrong passwords are limited per hour: 10 for one account from one network, 100 for one network, 100 for one account from everywhere; then `429 rate_limited` with `Retry-After`. A right password does not count. Only this route is affected: existing sign-ins and the other ways to sign in keep working |
| POST | `/api/v1/auth/apple` | `identity_token` (Sign in with Apple JWT), `nonce` (the raw nonce; the client passes its lowercase hex SHA-256 to Apple as `request.nonce`) | `200` access/refresh token pair plus `created` (true when this call created the account and its 3-day trial). The token must be RS256-signed by a current Apple key (`https://appleid.apple.com/auth/keys`, cached 1 h, unknown `kid` refetched at most once a minute), issued by `https://appleid.apple.com`, unexpired, with an audience listed in `APPLE_SIGN_IN_AUDIENCES` and a matching nonce. The Apple `sub` is linked to one account in `apple_identities`; a verified Apple email becomes the login email, otherwise a hidden `apple-…@reserved.invalid` placeholder is stored. A verified email already used by another account is never merged: `409 email_in_use`. Failures: `401 invalid_apple_token`, `403 account_disabled`, `503 apple_sign_in_not_enabled` when `APPLE_SIGN_IN_AUDIENCES` is empty, `503 apple_unavailable` when Apple's keys could not be fetched (try again later). Apple-only accounts have an unusable random password; they confirm profile changes with a new Apple token (see `account/identity`) and delete themselves with their username. After a deletion the same Apple ID can sign in again and gets a new account |
| POST | `/api/v1/auth/email-codes` | `email` | `202 {expires_in: 600, resend_after: 60}` and a six-digit code by email. The answer is the same whether or not the address has an account. `429 rate_limited` with `Retry-After`: one code a minute and 5 an hour per address, 20 an hour per client IP. `503 email_delivery_failed` when the mail server did not take the message (the address may ask again at once), `503 email_sign_in_not_enabled` until `EMAIL_SIGN_IN_ENABLED=true` |
| POST | `/api/v1/auth/email-codes/confirm` | `email`, `code`, optional `password` | `200` access/refresh token pair plus `created` (true when this call created the account and its 3-day trial). A code lives 10 minutes, works once and allows 5 attempts; a newer code replaces it. `400 invalid_email_code` covers wrong, expired and used-up codes and administrator accounts. `409 password_required`: the code is right, but the account was registered with an address nobody proved to own. Send the same code again together with the account's `password`; this happens once per account, and asking costs no attempt. Then `401 invalid_credentials` for a wrong password, `403 account_disabled` for a disabled account |
| POST | `/api/v1/auth/refresh` | `refresh_token` | rotated pair; replay revokes the complete refresh family. A sign-in lasts 90 days without a refresh (administrators: 30), and every refresh starts the time again |

Sign-in, Sign in with Apple, registration and refresh read optional device headers: `X-LiveTrans-Install-ID` (the same opaque id sent as `install_id`, 1–128 printable characters), `X-LiveTrans-Platform` (`ios`, `ipados`, `android`, `windows`, `macos`, `linux`, `chromeos` or `web`), `X-LiveTrans-Device-Model` (a marketing name such as `iPhone 16 Pro`, at most 64 characters) , `X-LiveTrans-App-Version` (at most 32) and, only when the client runs virtualized, `X-LiveTrans-Virtual` (`simulator` for Apple's Simulator, `emulator` for the Android Emulator, `vmware`, `virtualbox`, `parallels`, `hyperv`, `qemu`, `utm`; any other value is stored as `other`; a sign-in that reports a platform without it marks the device as real hardware). With an install id the issued refresh family is linked to that device (rotation keeps the link) and the device row is updated; values that do not validate are dropped, and a client without the headers signs in as before but is only listed once it starts a translation session. Headers rather than body fields keep older servers, which reject unknown JSON fields, working with newer clients.
| POST | `/api/v1/auth/registration-verifications`, `/api/v1/auth/registration-verifications/confirm` | | permanently disabled migration boundary: `503 registration_verification_not_enabled` even when legacy email verification configuration is present |
| GET | `/healthz`, `/api/v1/health` | | liveness |
| GET | `/readyz`, `/api/v1/ready` | | PostgreSQL readiness |
| GET | `/api/v1/config` | | non-secret service metadata |
| GET | `/api/v1/languages` | | `200 {"version": "<12-hex>", "languages": [{"code": "zh"}, ...]}`, `Cache-Control: no-store`. Lists only the speech-to-speech languages the Agent accepts in `start`; both services read the same `LIVETRANS_SPEECH_LANGUAGES` setting (comma-separated lowercase codes, default `zh,en,fr,vi`, unknown / text-only / duplicate codes fail startup). `version` is a fingerprint of the ordered list that changes whenever the list changes. Clients should grey out any language not listed |
| GET | `/api/v1/plans` | | `200 {"seconds_per_credit": 60, "plans": [{"plan": "free", "monthly_credits": 30}, {"plan": "pro", ...}, {"plan": "max", ...}]}`, `Cache-Control: no-store`. What a Credit is worth and what each plan on the plans page includes; `monthly_credits` is left out when the plan has no limit. Show usage as `seconds / seconds_per_credit`. Older servers answer `404`: keep the last known or built-in numbers. No authentication; read-only |

## Authenticated user

All endpoints below require exactly one `Authorization: Bearer <access JWT>`.

| Method | Path | Body / Result |
|---|---|---|
| POST | `/api/v1/auth/logout` | `refresh_token`; revokes its family |
| GET | `/api/v1/users/me` | current user |
| GET | `/api/v1/users/me/devices` | `{devices:[{id, install_id, platform?, model?, app_version?, virtual?, last_seen_at, created_at}]}`, most recently seen first; only devices still signed in: linked (through the sign-in headers) to a refresh token that is neither revoked nor expired, and not signed out remotely. A device that logs out, or leaves its tokens unused past their 90 days, drops off until it signs in again |
| DELETE | `/api/v1/users/me/devices/{deviceID}` | `204`; signs one of the caller's devices out remotely: revokes every refresh token linked to it and its active translation sessions, and hides it from the list. Its current access token stays valid until it expires (at most 15 minutes). `404 not_found` for an unknown, foreign or already signed-out device |
| POST | `/api/v1/users/me/devices/sign-out-others` | `refresh_token` (the caller's current one) plus the `X-LiveTrans-Install-ID` header; `204`; keeps only that refresh family, linked to that install id, and signs out every other device, including refresh families no device was ever linked to. `401` when the refresh token is not the caller's live token |
| GET | `/api/v1/account/overview` | safe username, latest entitlement status (`starts_at`, `period_starts_at` — the current billing period for a renewing App Store subscription, otherwise `starts_at` — `expires_at`, `active`, `remaining_seconds`) and caller-owned aggregate usage; never exposes email or phone |
| GET | `/api/v1/account/quota` | `plan` (`trial`, `package`, `pro`, `max`), `period_start`, `period_end`, `seconds_total`, `seconds_used`; the total is left out when the plan has no limit. `credits_total`/`credits_used` repeat the same seconds for older app builds. `403 no_entitlement` without an active plan; `404` until `QUOTA_ENABLED=true`. Allowances: `cloud-api/README.md` |
| GET | `/api/v1/account/usage?limit=1..50&offset>=0` | caller-owned paged session summaries, with `source_language`/`target_language` when the session recorded them; both pagination parameters are required |
| GET | `/api/v1/account/usage/stats?days=1..371[&tz=<IANA zone>][&end=YYYY-MM-DD][&previous_days=1..371]` | caller's usage summarized per local day, local start hour (`hours`, 24 values in seconds) and language pair (each pair also has `days`, its seconds per window day aligned with the top-level `days`, and `hours`, so charts can be split by pair; sessions without a pair are only in `unknown_language_seconds`), plus totals (seconds, sessions, active days, longest/current streak); `tz` defaults to UTC, `end` (a local date, not after today) defaults to today so clients page back by moving it; `previous_days` adds `previous` (from, to, seconds, sessions, active days) for the window that ends the day before `from`, so clients can compare with the last week or month in one request; at most 20000 sessions are read across both windows and `truncated` reports when more exist |
| GET | `/api/v1/account/usage/sessions?from=YYYY-MM-DD&to=YYYY-MM-DD[&tz=<IANA zone>][&source_language=..&target_language=..][&limit=1..500]` | the caller's used sessions (the same ones the stats count) that started between two local dates, both included and not after today, at most 31 days apart, newest first: `{time_zone, from, to, sessions:[{session_id, started_at, ended_at?, audio_seconds, source_language?, target_language?}], truncated}`; a language pair (both or neither) keeps only that pair; `limit` defaults to 200 and `truncated` reports more sessions; backs the session times on a language pair's detail page |
| GET | `/api/v1/account/identity` | `username`, `email` (empty for an Apple account that shared none), optional `masked_phone`, `email_verified`, `apple_linked` |
| PATCH | `/api/v1/account/identity` | `username`, optional `email` and `phone` (left out: unchanged) and exactly one confirmation: `current_password`; or `apple_identity_token` with `apple_nonce`, a new Sign in with Apple of the linked Apple ID; or `email_code`, a code from `auth/email-codes` sent to the current verified address. A new `email` can be proven with `new_email_code`, a code sent to that address; it is required unless the password confirms the change (`409 email_not_verified`). Returns only the public user profile. Wrong passwords count together with those at `auth/login`: `429 rate_limited` with `Retry-After`. Also `400 invalid_email_code`, `401 invalid_credentials`, `401 invalid_apple_token`, `503 apple_unavailable` |
| DELETE | `/api/v1/account` | `username`: the account's own, as `account/identity` returns it (an account from before usernames existed confirms with the placeholder shown there). `204`; signs every device out and clears history, recordings, feedback and preferences for good. `409 conflict` when the name does not match, `403 forbidden` for admins |
| GET | `/api/v1/account/storage` | `history` (`sessions`, `sessions_limit`, `turns`, `turns_limit`) and `recordings` (`count`, `count_limit`, `bytes`, `bytes_limit`): what the account keeps in the cloud. A part this deployment does not offer is `null` |
| GET | `/api/v1/account/preferences` | `{"preferences":{"start_mode","language_pairs":[{"source_language","target_language"}],"updated_at"}}`, or `{"preferences":null}` until something was saved. `start_mode` is `solo` or `face_to_face`: what the app opens in. `source_language` is the user's own side; the first pair is the default one |
| PUT | `/api/v1/account/preferences` | `start_mode` and `language_pairs` (1 to 12, in the order shown), always both: they replace what was saved. Optional `base_updated_at`: the `updated_at` this device last saw; `409 conflict` when another device saved since, then read again and apply the change to that. Without it the last request wins. `200` with the saved ones. `400 invalid_request` for an unknown mode, a pair of one language, or the same pair twice, also turned around. Any well-formed code is accepted, even one `GET /api/v1/languages` does not list |
| GET | `/api/v1/entitlements/current` | active, non-revoked entitlement |
| POST | `/api/v1/redemptions` | `code`; one-time canonicalized code redemption creates a fixed 365-day entitlement |
| POST | `/api/v1/purchases/apple` | `signed_transactions`: 1–20 StoreKit 2 JWS transactions (`Transaction.jwsRepresentation`), for a new purchase or for *Restore Purchases* (send every `Transaction.currentEntitlements` item). Each is verified offline against the pinned Apple Root CA - G3 (leaf/intermediate marker OIDs, ES256, chain valid at `signedDate`), then checked for an allowed `bundleId` and `environment`. Auto-renewable products listed in `APP_STORE_PRODUCTS` grant a `subscription` entitlement whose expiry follows the App Store; other genuine transactions are counted in `skipped`. One that an upgrade replaced (`isUpgraded`) changes nothing and counts as `applied`. Clients set `appAccountToken` to the user id when purchasing. Result `200 {subscription:{plan, product_id, expires_at, original_transaction_id}, applied, skipped}` (`plan` is `free`, `pro` or `max`). Errors: `400 invalid_transaction`, `403 app_account_token_mismatch`, `409 purchase_belongs_to_another_account` (the subscription is bound to the account that first submitted it; once that account is deleted, the next account that restores the purchase takes it over, even though the transaction still names the deleted one), `503 app_store_not_enabled` |
| GET | `/api/v1/subscriptions/current` | best active App Store subscription (Max over Pro, then latest expiry) or `{plan:"free"}` |
| POST/GET | `/api/v1/translation-sessions` | POST requires an opaque client `install_id` and optionally takes `source_language` and `target_language` together (short BCP 47 codes such as `zh`, `en`, `pt-BR`; only used for usage statistics, and a missing or unacceptable pair is dropped rather than refusing the session); at most 2 active sessions per user (`auth.TwoActiveTranslationSessionLimit`): creating a third ends the oldest active one, the requesting device's own first, with reason `replaced_by_device` instead of failing; GET lists caller-owned sessions. The `201` body is `session_id`, `user_id`, `install_id`, `expires_at`, `token` and `extends_while_connected`. `token` opens connections until `expires_at` (five minutes, or the end of the plan). With `extends_while_connected: true` a connection that is open keeps running past `expires_at`, as long as the Agent is connected and the plan is active, so clients need not swap sessions; a new connection after `expires_at` still needs a new session. One Qwen connection runs for at most an hour and then ends with `QWEN_SESSION_LIMIT` |
| POST | `/api/v1/translation-sessions/{sessionID}/end` | ends caller-owned session |
| POST | `/api/v1/translation-sessions/{sessionID}/revoke` | revokes caller-owned session |
| POST | `/api/v1/usage-records` | `session_id`, non-negative `audio_seconds`, `characters`; owner FK prevents cross-user writes. Statistics and allowances use what the Agent measured and fall back to this report only for a session the Agent never reported on |
| POST | `/api/v1/feedback` | `id` (lowercase UUID chosen by the client; sending the same one again is safe), `message` (1 to 2000 characters after trimming), optional `diagnostics` (text, at most 32 KiB; send it only when the user left "attach diagnostics" on, never audio). `201 {"id"}`. `429 rate_limited` with `Retry-After` after 10 messages in 24 hours; `409 conflict` when the id is somebody else's. Platform and app version come from the `X-LiveTrans-*` headers. Kept for 180 days; deleting the account deletes them |
| POST | `/api/v1/feedback/consents` | `granted` |
| POST | `/api/v1/feedback/artifacts` | `consent_id`, `object_key`; consent ownership is enforced, retention is exactly 14 days |
| GET | `/api/v1/feedback/artifacts/{artifactID}` | caller-owned artifact only |

### Disabled accounts and used-up allowances

| Where | Answer |
| --- | --- |
| Any authenticated route, `auth/refresh`, and `auth/login` with the right password, for an account an administrator disabled | `403 account_disabled`; refresh tokens are not rotated, so the account works again once it is enabled |
| The same for a deleted account, an outdated token or a wrong password | `401`, as before |
| `POST /api/v1/translation-sessions` with nothing left | `403 quota_exhausted` |
| A running translation, over the Agent WebSocket | `{"type":"error","code":"ACCOUNT_DISABLED"}` or `"QUOTA_EXHAUSTED"`, then the socket closes |

## Admin

管理员端点需要有效 access JWT 且 JWT `role=admin`。缺少或无效的 token 返回 `401`；已禁用用户返回 `403 account_disabled`；有效但非管理员 token 返回 `403`。所有 mutation 追加不可变 audit record。

### 列表读取

`GET /api/v1/admin/users?q=<email>&limit=<n>&offset=<n>` 返回：

```json
{"users":[{"id":"uuid","email":"admin@example.com","role":"admin","created_at":"2026-01-02T03:04:05Z"}]}
```

`q` 可选（最多 254 字符）；`limit` 默认 `50`、最大 `100`，无效值使用默认；`offset` 默认 `0`，负值按 `0` 处理。

`GET /api/v1/admin/feedback?limit=<n>&offset=<n>` 返回 `{"feedback":[{"id","user_id","username","message","diagnostics","platform","app_version","created_at"}]}`，最新的在前；空的字段不出现。

`GET /api/v1/admin/audit-logs?limit=<n>&offset=<n>` 返回：

```json
{"audit_logs":[{"id":"uuid","admin_id":"uuid","action":"user.disabled","target_type":"user","target_id":"uuid","metadata":{},"created_at":"2026-01-02T03:04:05Z"}]}
```

审计 `limit`/`offset` 使用与用户列表相同的默认和上限。`target_id` 可选。服务端 HTTP DTO 固定把审计 `metadata` 投影为 `{}`；绝不把存储层的开放 metadata、secret 或任意嵌套值暴露给浏览器。

### 其他管理员端点

- `POST /api/v1/admin/users/{userID}/disable`
- `GET /api/v1/admin/users/{userID}/entitlements?limit=&offset=`
- `GET /api/v1/admin/users/{userID}/translation-sessions?limit=&offset=`
- `POST /api/v1/admin/users/{userID}/translation-sessions/{sessionID}/revoke`
- `GET /api/v1/admin/users/{userID}/usage-records?limit=&offset=`
- `POST /api/v1/admin/users/{userID}/entitlements` — grant a stacked 365-day entitlement.
- `POST /api/v1/admin/users/{userID}/entitlements/{entitlementID}/revoke`
- `GET /api/v1/admin/code-batches?limit=&offset=` — returns batch counts and disabled status, never plaintext codes.
- `POST /api/v1/admin/code-batches` — `{ "name": "…", "count": 1..1000 }`; response includes plaintext codes once only.
- `POST /api/v1/admin/code-batches/{batchID}/disable` — disables every still-unredeemed code in the batch; redeemed entitlements are unaffected.
- `POST /api/v1/admin/password` — `{ "current_password", "new_password" }`（JSON body 上限 16 KiB）。认证成功且当前密码验证通过后返回 `204 No Content`；错误码：`400 invalid_request`（畸形/超限 body 或新密码不满足策略）、`400 password_unchanged`、`403 invalid_current_password`。成功后账户 `auth_version` 加一，**旧 access token 立即失效，全部 refresh token 立即撤销**，客户端必须用新密码重新登录。审计追加 `admin.password.change`，metadata 固定为 `{}`，不含密码、hash 或其他敏感信息。

The first administrator is created offline with `bootstrap-admin <username>` and both email and password supplied as separate standard-input lines. It is idempotent only for the same username/email, refuses to create a different administrator once one exists, and accepts only a PostgreSQL URL targeting `127.0.0.1:15432`; no public bootstrap route is exposed.

### 离线管理员安全替换

- `GET /api/v1/admin/setup/status` 为未认证端点，仅返回 `{ "enabled": true|false }`，表示当前是否存在可兑换的 setup challenge；不返回 challenge ID、到期时间或 token。
- `POST /api/v1/admin/setup` 为未认证恢复端点，JSON body 为 `{ "setup_token", "username", "email", "password" }`。成功返回 `201 { "status": "configured" }`；无效、过期或已使用的 token 返回 `403 setup_unavailable`。该端点不签发 session。
- 使用服务器本机的 `admin-setup-token` 生成 token。CLI 只读取显式 `CLOUD_API_ADMIN_SETUP_DATABASE_URL`，该 URL 必须使用独立运维数据库角色并指向 `127.0.0.1:15432`；不得复用 Cloud API 运行角色。token 仅有效 **15 分钟**且只能成功兑换一次；数据库只保存 SHA-256 digest，绝不保存明文 token。
- 成功兑换在一个事务中：停用全部旧管理员、撤销其 refresh token、将旧用户名/邮箱改为不可恢复的 tombstone，从而允许新管理员复用原用户名和邮箱，并追加 `admin.setup.replace` 审计记录。审计 metadata 仅含 challenge 标识，不含邮箱、密码或 token。
- 把 CLI 输出保存到仅当前用户可读的文件，例如：`umask 077; CLOUD_API_ADMIN_SETUP_DATABASE_URL="$ADMIN_SETUP_DATABASE_URL" admin-setup-token > admin-setup-token.txt`。通过受控本机渠道读取后尽快删除该文件。不要把 token 或 DSN 放进命令行参数、shell history、URL、查询参数、截图或日志；生产应从 root-only 文件或 systemd credential 注入环境变量，token 仅在 HTTPS 请求 body 中提交。

## App Store Server Notifications

`POST /api/v1/app-store/notifications` is public and called by Apple (App Store Server Notifications **V2**; configure this URL for both Production and Sandbox in App Store Connect). Body `{signedPayload}` is verified like a transaction; the embedded `signedTransactionInfo` renews, upgrades, refunds (`revocationDate` revokes the entitlement) or re-subscribes the bound subscription. The transaction bought last decides, even when it ends sooner (a yearly plan changed to a monthly one). Earlier ones arriving late, and refunds of them, change nothing. After a refund, a copy signed before it does not restore access; a reversed refund does. A renewal that arrives up to a day early extends the expiry at once; the plan and the allowance change when its period begins, and until then `subscriptions/current` leaves out `product_id` if the plan is about to change. Test pings, other environments, unlisted products and subscriptions nobody has bound are acknowledged with `200`; a forged or foreign-bundle payload gets `400`; transient storage failures return `500` so Apple retries. Each processed `notificationUUID` is logged once in `app_store_notifications`.

## Translation JWT / main Agent contract

`POST /api/v1/translation-sessions` returns a short-lived token signed with the distinct session HMAC key:

- `alg=HS256`, `typ=translation_session`, one configured `iss` and `aud`;
- `sub == user_id`, plus `user_id`, `session_id`, `install_id`, `entitlement_id`, `scope=translation`, `iat`, `nbf`, `exp`, `jti`;
- `install_id` is provided by the client and stored on the session/device; **it is never an entitlement ID**.

Use it only in the Agent WebSocket protocols `translation.v1` and `translation.jwt.<token>`, with matching `start.userId`, `start.sessionId`, and `start.installId`.

## Runtime configuration

`TOKEN_ISSUER`, `ACCESS_TOKEN_AUDIENCE`, `TRANSLATION_SESSION_AUDIENCE`, `ACCESS_TOKEN_HS256_KEY`, and `TRANSLATION_SESSION_HS256_KEY` are mandatory. Audiences and keys must be distinct; both keys require at least 32 bytes. Production secret injection must supply the keys—do not commit or log them.

`CAPTCHA_SECRET` (at least 32 bytes) is mandatory and fail-closed: it backs captcha answer hashing and per-IP rate-limit keys, and startup refuses to run without it. `EMAIL_VERIFICATION_ENABLED` and its SMTP settings are retained for rollback configuration compatibility only; they no longer enable any registration route.

`EMAIL_SIGN_IN_ENABLED` (default `false`) turns on sign-in by email code. It needs `EMAIL_SIGN_IN_SECRET` (at least 32 bytes, its own random value; changing it voids the codes on their way) and the `SMTP_*` settings; in production `SMTP_HOST` must stay a loopback relay (`docs/operations/email-registration-smtp.md`). Apply migration `000024_email_sign_in` before deploying this version, enabled or not. Email sign-in creates accounts without a captcha: receiving the code takes its place.

`APPLE_SIGN_IN_AUDIENCES` (optional, comma separated) lists the iOS bundle identifiers accepted for Sign in with Apple, e.g. `com.livetrans.ios`. Empty keeps `POST /api/v1/auth/apple` returning `503 apple_sign_in_not_enabled`. Apply migration `000016_apple_sign_in` before enabling it.

`APP_STORE_PRODUCTS` (optional) maps App Store product IDs to plans, e.g. `com.livetrans.pro.monthly=pro,com.livetrans.pro.yearly=pro,com.livetrans.max.monthly=max,com.livetrans.max.yearly=max`; empty keeps purchase and notification routes returning `503 app_store_not_enabled`. `APP_STORE_BUNDLE_IDS` defaults to `APPLE_SIGN_IN_AUDIENCES`. `APP_STORE_ENVIRONMENTS` defaults to `Production`; add `Sandbox` only while testing with TestFlight or sandbox accounts, because sandbox purchases are free. Apply migration `000017_app_store_subscriptions` first.
