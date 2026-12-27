# Cloud API operations

## Apply schema migrations

Use the focused migration runner. It accepts only the explicit `up` command,
never invokes down migrations, records a SHA-256 checksum ledger, and does not
log the database URL.

```bash
cd cloud-api
CLOUD_API_MIGRATE_DATABASE_URL="$EXPLICIT_DATABASE_URL" \
  go run ./cmd/migrate up
```

`--database-url` is an equivalent explicit input. The runner reads the
repository migration directory by default; use `-migrations-dir` only when the
repository migrations are mounted at another path, such as Compose.

The runner fails closed before connecting: a host invocation accepts only the
exact `127.0.0.1:15432` target. `localhost`, IPv6, Unix sockets, multi-host
DSNs, query-string host overrides, every other port, and every other host are
rejected without echoing the DSN. Compose is the sole narrow exception: its
one-shot `migrate` service receives `postgres:5432` through the controlled
`CLOUD_API_MIGRATE_DATABASE_URL` environment variable and sets
`CLOUD_API_MIGRATE_COMPOSE_SERVICE=1`. Never put a real DSN in command argv.

For real PostgreSQL tests, set `CLOUD_API_TEST_DATABASE_URL` only to the
isolated Cloud database listener at `127.0.0.1:15432`. Tests skip only when the
variable is absent. Once it is set, an unsafe or malformed target fails before
opening a connection; do not use the migration runner or test suite against
`127.0.0.1:5432`.

Run the captcha registration contract (lifecycle, conflict rollback charging
the per trusted IP window, one-time concurrent consumption, and migration
rollback idempotency) against real PostgreSQL:

```bash
docker compose up -d postgres   # isolated 127.0.0.1:15432 listener
cd cloud-api
CLOUD_API_TEST_DATABASE_URL='postgres://cloud:cloud-dev-only@127.0.0.1:15432/cloud?sslmode=disable' \
  go test -tags=integration -count=1 -v \
    -run 'TestCaptchaRegistrationLifecycleIntegration|TestCaptchaMigrationDownIsIdempotentIntegration' \
    ./integration
```

CI must provide this same isolated listener and treat a skip of these tests
as a failure: the PostgreSQL-backed contract (captcha consumption semantics,
conflict rollback versus committed rate windows, and migration rollback
idempotency) must never silently drop out of verification. A local run
without the variable exercises only the unit suites.

Existing volumes created by the former `docker-entrypoint-initdb.d` setup have
Cloud tables but no migration ledger. The runner deliberately fails closed
instead of replaying `000001` over them. For disposable development data,
remove and recreate the dedicated `cloud-postgres-data` volume through the
approved operator workflow. For data that must be retained, have an operator
first verify the schema matches all repository migration checksums, then restore
or adopt the matching ledger using a reviewed backup/recovery procedure; do not
manually mark unknown migrations as applied.

`docker compose up` runs the same runner after PostgreSQL becomes healthy and
before starting `cloud-api`. The published PostgreSQL host mapping remains
`127.0.0.1:15432:5432`.

## Cloud copies of recordings (optional)

Off by default. The server then exposes no recording routes and stores no audio.
API.md documents the routes.

| Setting | Default | Meaning |
|---|---|---|
| `RECORDINGS_ENABLED` | `false` | Mounts the routes. Requires `HISTORY_ENABLED=true` with its key |
| `RECORDINGS_DIR` | none | Absolute path of an existing directory the service can write to |
| `RECORDINGS_MAX_BYTES` | `104857600` (100 MiB) | Largest single recording, about 7 hours at 14 MB per hour |
| `RECORDINGS_USER_MAX_BYTES` | `2147483648` (2 GiB) | Total per user, about 150 hours |

With recordings enabled, a missing or unwritable directory, disabled history, or
invalid limits stop startup.

- Apply migration `000022_history_recordings` before starting this version, even
  with recordings disabled: deleting a session or account uses its table.
- Create the directory with mode `0700`, owned by the service user, on a volume
  sized for the expected users. There is no limit across all users.
- Files are encrypted under `HISTORY_ROOT_KEY`; losing that key loses the audio.
  The directory and the database belong together: back up and restore both.
- A reverse proxy must allow request bodies of `RECORDINGS_MAX_BYTES` and
  transfers of up to an hour.
- Several instances must share one directory.
- After switching the feature off, deletions still mark recordings as deleted,
  but the files stay until it is on again. To retire it, delete the directory.

## Usage allowances

Off by default. `QUOTA_ENABLED=true` turns monthly speech allowances on; `QUOTA_MONTHLY_MINUTES` (for example `pro=240,max=0`) overrides single plans, `0` meaning no limit. Apply migration `000023_session_audio` before deploying this version even with allowances off, because the Agent reports speech seconds either way. Defaults per month: package and Pro 3 hours, Max 8 hours; a trial gets 30 minutes in total. Only speech actually sent to the translator counts.
