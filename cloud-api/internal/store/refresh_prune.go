package store

import (
	"context"
	"time"
)

// PruneDeadRefreshFamilies deletes up to limit whole refresh-token families in
// which every token expired at or before cutoff, oldest first, and reports how
// many rows went.
//
// A family gains a row on every refresh, and nothing deleted them before. Only
// families that are wholly dead go: a token of a live family, even a rotated
// one that expired long ago, is kept, because replaying it is how a stolen
// token is noticed (RotateRefreshToken then revokes the whole family). A dead
// family cannot gain a row (rotation needs a token that has not expired), so
// the delete cannot race a refresh, and deleting the whole family in one
// statement keeps the replaced_by_id links valid.
func (p *Postgres) PruneDeadRefreshFamilies(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	tag, err := p.pool.Exec(ctx, `DELETE FROM refresh_tokens WHERE family_id IN (
		SELECT family_id FROM refresh_tokens GROUP BY family_id HAVING max(expires_at) <= $1 ORDER BY max(expires_at) LIMIT $2)`, cutoff.UTC(), limit)
	if err != nil {
		return 0, storeErr(err)
	}
	return tag.RowsAffected(), nil
}
