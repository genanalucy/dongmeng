#!/usr/bin/env bash
# Daily database backup and the check that it can really be restored.
# Usage: db-backup.sh backup | check
# Settings come from the environment: see ops.env.example.
set -euo pipefail
umask 077
export LC_ALL=C

dir="${BACKUP_DIR:-/opt/dngmeng/backups/daily}"
keep_days="${BACKUP_KEEP_DAYS:-14}"
keep_min=3
scratch_prefix='livetrans_restore_check_'
action="${1:-}"
partial=''
scratch=''
keyring=''

say() { printf 'db-backup: %s\n' "$*"; }
fail() { printf 'db-backup: %s\n' "$*" >&2; exit 1; }
sql() { psql -X -w -q -A -t -v ON_ERROR_STOP=1 "$@" | tr -d '\r'; }
now() { date -u +%s; }

finish() {
  local status=$?
  trap - EXIT
  [[ -z "$partial" ]] || rm -f -- "$partial" "$partial.gpg"
  [[ -z "$keyring" ]] || rm -rf -- "$keyring"
  if [[ -n "$scratch" ]]; then
    sql -d postgres -c "DROP DATABASE IF EXISTS $scratch" || true
  fi
  # health-check.sh reports a failure newer than the last success.
  if ((status != 0)) && [[ -d "$dir" ]]; then now >"$dir/.last-$action-failure" || true; fi
  exit "$status"
}

newest() { find "$dir" -maxdepth 1 -type f -name 'livetrans-*.dump' | sort | tail -n 1; }

backup() {
  local size free stamp file users version
  size="$(sql -c 'SELECT pg_database_size(current_database())')"
  free="$(df -Pk -- "$dir" | awk 'NR==2 {printf "%.0f", $4 * 1024}')"
  ((free > size)) || fail "not enough room: the database has $size bytes, $dir has $free free"

  version="$(sql -c 'SELECT max(version) FROM schema_migrations')"
  # Accounts are never removed, so a complete backup has at least this many.
  users="$(sql -c 'SELECT count(*) FROM users')"
  stamp="$(date -u +%Y%m%dT%H%M%SZ)"
  file="$dir/livetrans-$stamp.dump"
  partial="$file.partial"
  pg_dump -w -Fc -f "$partial"
  pg_restore --list "$partial" >/dev/null
  printf 'version=%s\nusers=%s\n' "$version" "$users" >"$file.info"
  mv -- "$partial" "$file"
  partial=''
  (cd "$dir" && sha256sum "$(basename "$file")" >"$(basename "$file").sha256")
  sync

  if [[ -n "${BACKUP_COPY_COMMAND:-}" ]]; then
    [[ -r "${BACKUP_PUBLIC_KEY:-}" ]] || fail 'BACKUP_PUBLIC_KEY is needed: a copy never leaves this server unencrypted'
    partial="$file.partial"
    keyring="$(mktemp -d)"
    GNUPGHOME="$keyring" gpg --batch --yes --quiet --trust-model always --recipient-file "$BACKUP_PUBLIC_KEY" --output "$partial.gpg" --encrypt "$file"
    "$BACKUP_COPY_COMMAND" "$partial.gpg" "$(basename "$file").gpg" || fail 'the copy to the other place failed; the local backup is fine'
    rm -f -- "$partial.gpg"
    partial=''
  fi

  # Only after a good new backup, and never the last few.
  local old
  find "$dir" -maxdepth 1 -type f -name 'livetrans-*.dump' | sort | head -n -"$keep_min" | while IFS= read -r old; do
    if [[ -n "$(find "$old" -mtime +"$keep_days")" ]]; then
      rm -f -- "$old" "$old.info" "$old.sha256"
      say "removed $(basename "$old")"
    fi
  done
  now >"$dir/.last-backup-success"
  say "saved $(basename "$file"), $(wc -c <"$file" | tr -d ' ') bytes, $users accounts, migration $version"
}

check() {
  local file version users restored_version restored_users stale started name error
  file="$(newest)"
  [[ -n "$file" ]] || fail 'there is no backup to check'
  (cd "$dir" && sha256sum --quiet -c "$(basename "$file").sha256") || fail "$(basename "$file") is damaged"
  version="$(sed -n 's/^version=//p' "$file.info")"
  users="$(sed -n 's/^users=//p' "$file.info")"
  [[ -n "$version" && -n "$users" ]] || fail "$(basename "$file").info is incomplete"

  # Leftovers of a check that was killed. Only this script uses the prefix; a
  # newer one may belong to a check of another database on this server.
  sql -d postgres -c "SELECT datname FROM pg_database WHERE starts_with(datname, '$scratch_prefix')" | while IFS= read -r stale; do
    if [[ "$stale" =~ ^${scratch_prefix}([0-9]+)$ ]] && (($(now) - BASH_REMATCH[1] > 3 * 3600)); then sql -d postgres -c "DROP DATABASE IF EXISTS $stale"; fi
  done
  # finish() drops $scratch, so it is only set once the database is ours: another
  # check may have taken the same name in the same second.
  for _ in {1..10}; do
    name="$scratch_prefix$(now)"
    if error="$(sql -d postgres -c "CREATE DATABASE $name TEMPLATE template0" 2>&1)"; then
      scratch="$name"
      break
    fi
    sleep 1
  done
  [[ -n "$scratch" ]] || fail "cannot create a database to restore into: $error"
  started="$(now)"
  pg_restore -w --exit-on-error --no-owner --no-privileges -d "$scratch" "$file"
  restored_version="$(sql -d "$scratch" -c 'SELECT max(version) FROM schema_migrations')"
  restored_users="$(sql -d "$scratch" -c 'SELECT count(*) FROM users')"
  [[ "$restored_version" == "$version" ]] || fail "restored migration $restored_version, expected $version"
  ((restored_users >= users)) || fail "restored $restored_users accounts, expected at least $users"
  now >"$dir/.last-check-success"
  say "restored $(basename "$file") in $(($(now) - started)) s: $restored_users accounts, migration $restored_version"
}

[[ "$action" == backup || "$action" == check ]] || fail 'usage: db-backup.sh backup | check'
[[ -n "${PGDATABASE:-}" ]] || fail 'PGDATABASE is not set'
[[ "$keep_days" =~ ^[0-9]+$ ]] || fail 'BACKUP_KEEP_DAYS must be a number'
mkdir -p -- "$dir"
if command -v flock >/dev/null; then
  exec 9>"$dir/.lock"
  flock -w 600 9 || fail 'another backup or check is still running'
fi
trap finish EXIT
trap 'exit 143' TERM
trap 'exit 130' INT
"$action"
