package index

import (
	"context"
	"fmt"
	"slices"
	"time"
)

// Operation states of the write journal.
const (
	OpPending    = "pending"
	OpApplied    = "applied"
	OpFailed     = "failed"
	OpUncertain  = "uncertain"
	OpNotApplied = "not_applied"
)

// Operation is one journaled write attempt.
type Operation struct {
	ID, Client, Tool, Path, ContentHash string
	BaseHash                            string // revision an update was based on; "" for creates
	State, Error                        string
	CreatedAt, UpdatedAt                time.Time
}

// InsertOperation adds op to the journal.
func (x *Index) InsertOperation(ctx context.Context, op Operation) error {
	_, err := x.db.ExecContext(ctx, `INSERT INTO operations
  (id, client, tool, path, content_hash, base_hash, state, error, created_at, updated_at)
  VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		op.ID, op.Client, op.Tool, op.Path, op.ContentHash, op.BaseHash, op.State, op.Error,
		formatTime(op.CreatedAt), formatTime(op.UpdatedAt))
	if err != nil {
		return fmt.Errorf("index: insert operation: %w", err)
	}
	return nil
}

// SetOperationState sets the state and error text of operation id.
func (x *Index) SetOperationState(ctx context.Context, id, state, errText string, at time.Time) error {
	res, err := x.db.ExecContext(ctx, "UPDATE operations SET state = ?, error = ?, updated_at = ? WHERE id = ?",
		state, errText, formatTime(at), id)
	if err != nil {
		return fmt.Errorf("index: set operation state: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return fmt.Errorf("index: set operation state: no operation %q", id)
	}
	return nil
}

// OperationsByState returns the operations in state, oldest first.
func (x *Index) OperationsByState(ctx context.Context, state string) ([]Operation, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT id, client, tool, path, content_hash, base_hash, state, error, created_at, updated_at
  FROM operations WHERE state = ?`, state)
	if err != nil {
		return nil, fmt.Errorf("index: operations by state: %w", err)
	}
	defer rows.Close()
	var ops []Operation
	for rows.Next() {
		var op Operation
		var created, updated string
		if err := rows.Scan(&op.ID, &op.Client, &op.Tool, &op.Path, &op.ContentHash, &op.BaseHash, &op.State, &op.Error, &created, &updated); err != nil {
			return nil, fmt.Errorf("index: operations by state: %w", err)
		}
		if op.CreatedAt, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, fmt.Errorf("index: operation %q: created_at: %w", op.ID, err)
		}
		if op.UpdatedAt, err = time.Parse(time.RFC3339Nano, updated); err != nil {
			return nil, fmt.Errorf("index: operation %q: updated_at: %w", op.ID, err)
		}
		ops = append(ops, op)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("index: operations by state: %w", err)
	}
	// RFC 3339 strings with trimmed fractions don't sort as text, so sort the
	// parsed times.
	slices.SortStableFunc(ops, func(a, b Operation) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return ops, nil
}

// MarkPendingUncertain sets every pending operation to uncertain and returns
// how many there were. A pending row at startup is a write whose outcome the
// previous process never recorded.
func (x *Index) MarkPendingUncertain(ctx context.Context, at time.Time) (int, error) {
	res, err := x.db.ExecContext(ctx, "UPDATE operations SET state = ?, updated_at = ? WHERE state = ?",
		OpUncertain, formatTime(at), OpPending)
	if err != nil {
		return 0, fmt.Errorf("index: mark pending operations: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("index: mark pending operations: %w", err)
	}
	return int(n), nil
}

// DeleteResolvedOperations deletes applied, failed and not_applied
// operations last updated before before. Uncertain ones are kept.
func (x *Index) DeleteResolvedOperations(ctx context.Context, before time.Time) (int, error) {
	// The first 19 characters (to the second) of a UTC RFC 3339 time sort as
	// text, so SQL narrows the rows and Go compares the exact times.
	rows, err := x.db.QueryContext(ctx, `SELECT id, updated_at FROM operations
  WHERE state IN (?, ?, ?) AND substr(updated_at, 1, 19) <= ?`,
		OpApplied, OpFailed, OpNotApplied, formatTime(before)[:19])
	if err != nil {
		return 0, fmt.Errorf("index: delete operations: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id, updated string
		if err := rows.Scan(&id, &updated); err != nil {
			rows.Close()
			return 0, fmt.Errorf("index: delete operations: %w", err)
		}
		if t, err := time.Parse(time.RFC3339Nano, updated); err == nil && t.Before(before) {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("index: delete operations: %w", err)
	}
	for _, id := range ids {
		if _, err := x.db.ExecContext(ctx, "DELETE FROM operations WHERE id = ?", id); err != nil {
			return 0, fmt.Errorf("index: delete operation: %w", err)
		}
	}
	return len(ids), nil
}
