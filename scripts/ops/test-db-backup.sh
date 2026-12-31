#!/usr/bin/env bash
# Tests db-backup.sh against a throwaway PostgreSQL. Needs PGHOST, PGPORT,
# PGUSER and PGPASSWORD of a local test server; it creates its own database.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
[[ "${PGHOST:-}" == 127.0.0.1 && "${PGPORT:-}" == 15432 ]] || { echo 'only against 127.0.0.1:15432' >&2; exit 2; }
work="$(mktemp -d)"
export PGDATABASE=livetrans_backup_test BACKUP_DIR="$work/backups with space"
q() { psql -X -w -q -A -t -v ON_ERROR_STOP=1 "$@" | tr -d '\r'; }
drop() { q -d postgres -c "DROP DATABASE IF EXISTS $PGDATABASE" 2>/dev/null; }
trap 'drop; rm -rf -- "$work"' EXIT
bad() { echo "FAIL: $*" >&2; exit 1; }
run() { bash "$here/db-backup.sh" "$@" >"$work/out" 2>&1; }
dumps() { find "$BACKUP_DIR" -name 'livetrans-*.dump' | wc -l | tr -d ' '; }
all_scratches() { q -d postgres -c "SELECT datname FROM pg_database WHERE starts_with(datname,'livetrans_restore_check_') ORDER BY 1"; }

drop
q -d postgres -c "CREATE DATABASE $PGDATABASE"
q -c "CREATE TABLE schema_migrations(version text primary key); INSERT INTO schema_migrations VALUES ('000025'),('000026');
      CREATE TABLE users(id int primary key, email text unique); INSERT INTO users SELECT g, g || '@example.com' FROM generate_series(1,500) g"

run backup || { cat "$work/out"; bad 'backup'; }
[[ "$(dumps)" == 1 && -s "$BACKUP_DIR/.last-backup-success" ]] || bad 'no backup was kept'
# One was left behind long ago, the other belongs to a check that still runs.
running="livetrans_restore_check_$(($(date -u +%s) - 60))"
q -d postgres -c 'CREATE DATABASE livetrans_restore_check_1000' -c "CREATE DATABASE $running"
run check || { cat "$work/out"; bad 'check'; }
[[ "$(all_scratches)" == "$running" ]] || bad "scratch databases: $(all_scratches)"
q -d postgres -c "DROP DATABASE $running"
grep -q '500 accounts, migration 000026' "$work/out" || bad 'the check did not compare the content'

# Checks of several databases on one server may start in the same second.
together=()
for n in 1 2 3 4; do
  cp -r "$BACKUP_DIR" "$work/twin$n"
  BACKUP_DIR="$work/twin$n" bash "$here/db-backup.sh" check >"$work/twin$n.out" 2>&1 &
  together+=("$!")
done
for n in 1 2 3 4; do wait "${together[n - 1]}" || { cat "$work/twin$n.out"; bad "check $n of 4 at the same time"; }; done
[[ -z "$(all_scratches)" ]] || bad "scratch databases: $(all_scratches)"

# Old backups go, but never the last three.
for day in 01 02 03 04; do
  cp "$(find "$BACKUP_DIR" -name 'livetrans-2*.dump' | head -n 1)" "$BACKUP_DIR/livetrans-202001${day}T000000Z.dump"
  touch -d "2020-01-$day" "$BACKUP_DIR/livetrans-202001${day}T000000Z.dump"
done
echo keep >"$BACKUP_DIR/not-ours.dump"; touch -d 2020-01-01 "$BACKUP_DIR/not-ours.dump"
sleep 1
run backup || { cat "$work/out"; bad 'second backup'; }
[[ "$(dumps)" == 3 && -e "$BACKUP_DIR/not-ours.dump" ]] || bad "kept $(dumps) backups"

# The copy that leaves the server is encrypted, and nothing else is.
export GNUPGHOME="$work/gpg"; mkdir "$GNUPGHOME"; chmod 700 "$GNUPGHOME"
gpg --batch --quiet --passphrase '' --quick-gen-key 'backup test' default default never 2>/dev/null
gpg --batch --quiet --armor --export >"$work/key.asc"
printf '#!/usr/bin/env bash\ncp "$1" "%s/away/$2"\n' "$work" >"$work/copy"; chmod +x "$work/copy"; mkdir "$work/away"
if BACKUP_COPY_COMMAND="$work/copy" run backup; then bad 'copied without a key'; fi
[[ -z "$(ls "$work/away")" ]] || bad 'an unencrypted copy left'
sleep 1
BACKUP_COPY_COMMAND="$work/copy" BACKUP_PUBLIC_KEY="$work/key.asc" run backup || { cat "$work/out"; bad 'copy'; }
away="$(find "$work/away" -type f)"
gpg --batch --quiet --decrypt "$away" 2>/dev/null | cmp - "$BACKUP_DIR/$(basename "$away" .gpg)" || bad 'the copy is not the backup'
[[ -z "$(find "$BACKUP_DIR" -name '*.partial*')" ]] || bad 'a partial file stayed'
if BACKUP_COPY_COMMAND=false BACKUP_PUBLIC_KEY="$work/key.asc" run backup; then bad 'a failed copy went unnoticed'; fi
[[ -s "$BACKUP_DIR/.last-backup-failure" ]] || bad 'the failure was not noted'

# A damaged and an incomplete backup are both found.
last="$(find "$BACKUP_DIR" -name 'livetrans-*.dump' | sort | tail -n 1)"
cp "$last" "$work/good"
printf x >>"$last"
if run check; then bad 'damage went unnoticed'; fi
cp "$work/good" "$last"; sed -i 's/^users=.*/users=501/' "$last.info"
if run check; then bad 'missing accounts went unnoticed'; fi
grep -q 'expected at least 501' "$work/out" || { cat "$work/out"; bad 'wrong reason'; }
[[ -z "$(all_scratches)" && -s "$BACKUP_DIR/.last-check-failure" ]] || bad 'after a failed check'
if PGDATABASE=livetrans_absent run backup; then bad 'an absent database was backed up'; fi
echo 'db-backup: all tests passed'
