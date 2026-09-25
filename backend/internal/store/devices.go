package store

import (
	"context"
	"encoding/json"

	"scada/internal/config"
)

func (s *Store) Overrides(ctx context.Context) ([]config.Override, error) {
	rows, err := s.DB.Query(ctx, `SELECT spec FROM devices ORDER BY full_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []config.Override
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var o config.Override
		if json.Unmarshal(raw, &o) == nil {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveOverride(ctx context.Context, o config.Override, user string) error {
	raw, _ := json.Marshal(o)
	_, err := s.DB.Exec(ctx, `INSERT INTO devices (full_id, source, spec, updated_by) VALUES ($1,$2,$3,$4)
		ON CONFLICT (full_id) DO UPDATE SET spec=EXCLUDED.spec, updated_by=EXCLUDED.updated_by, updated_at=now()`,
		o.FullID, o.Source, raw, user)
	return err
}

func (s *Store) Structure(ctx context.Context) ([]config.StructOverride, error) {
	rows, err := s.DB.Query(ctx, `SELECT spec FROM structure ORDER BY kind, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []config.StructOverride
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var o config.StructOverride
		if json.Unmarshal(raw, &o) == nil {
			out = append(out, o)
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveStructure(ctx context.Context, o config.StructOverride, user string) error {
	raw, _ := json.Marshal(o)
	_, err := s.DB.Exec(ctx, `INSERT INTO structure (kind, id, spec, updated_by) VALUES ($1,$2,$3,$4)
		ON CONFLICT (kind, id) DO UPDATE SET spec=EXCLUDED.spec, updated_by=EXCLUDED.updated_by, updated_at=now()`,
		o.Kind, o.ID, raw, user)
	return err
}

func (s *Store) DeleteOverride(ctx context.Context, fullID string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM devices WHERE full_id=$1`, fullID)
	return err
}
