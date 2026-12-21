package main

import (
	"context"
	"database/sql"
	"errors"
)

// Replace only the eligibility index. Histories, receipts and terminal outcomes stay byte-for-byte unchanged.
func (s *sqliteStore) upgradeDelegationInterruptionSchema(ctx context.Context) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
			return err
		}
		if version == 7 {
			return nil
		}
		if version != 6 {
			return errors.New("Interrupted delegation recovery requires publication schema 6.")
		}
		_, err := tx.ExecContext(ctx, `DROP INDEX data_delegation_batches_active_parent;
CREATE UNIQUE INDEX data_delegation_batches_active_parent ON data_delegation_batches(x_parentSessionId) WHERE x_state<>'settled' OR x_delivery IN ('pending','sending','uncertain') OR (x_outcome='finality_unconfirmed' AND x_delivery<>'interrupted');
PRAGMA user_version=7`)
		return err
	})
}
