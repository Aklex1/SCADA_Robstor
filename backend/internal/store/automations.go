package store

import (
	"context"
	"encoding/json"
)

// Automations are stored as opaque JSON specs; the engine (core) owns the schema.

type AutomationRow struct {
	ID   int64
	Spec json.RawMessage
}

func (s *Store) Automations(ctx context.Context) ([]AutomationRow, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, spec FROM automations ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AutomationRow
	for rows.Next() {
		var r AutomationRow
		if err := rows.Scan(&r.ID, &r.Spec); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) CountAutomations(ctx context.Context) (int, error) {
	var n int
	return n, s.DB.QueryRow(ctx, `SELECT count(*) FROM automations`).Scan(&n)
}

func (s *Store) InsertAutomation(ctx context.Context, spec any, user string) (int64, error) {
	raw, _ := json.Marshal(spec)
	var id int64
	err := s.DB.QueryRow(ctx, `INSERT INTO automations (spec, updated_by) VALUES ($1,$2) RETURNING id`, raw, user).Scan(&id)
	return id, err
}

func (s *Store) UpdateAutomation(ctx context.Context, id int64, spec any, user string) error {
	raw, _ := json.Marshal(spec)
	_, err := s.DB.Exec(ctx, `UPDATE automations SET spec=$2, updated_by=$3, updated_at=now() WHERE id=$1`, id, raw, user)
	return err
}

func (s *Store) DeleteAutomation(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM automations WHERE id=$1`, id)
	return err
}
