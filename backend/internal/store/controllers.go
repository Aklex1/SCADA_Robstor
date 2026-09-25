package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

type Controller struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Username  string    `json:"username"`
	Secret    string    `json:"-"` // encrypted
	Bridge    bool      `json:"bridge"`
	Enabled   bool      `json:"enabled"`
	UpdatedBy string    `json:"updated_by"`
	UpdatedAt time.Time `json:"updated_at"`
}

const ctrlCols = `id, type, title, url, username, secret, bridge, enabled, updated_by, updated_at`

func scanCtrl(r pgx.CollectableRow) (Controller, error) {
	var c Controller
	return c, r.Scan(&c.ID, &c.Type, &c.Title, &c.URL, &c.Username, &c.Secret, &c.Bridge, &c.Enabled, &c.UpdatedBy, &c.UpdatedAt)
}

func (s *Store) Controllers(ctx context.Context) ([]Controller, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+ctrlCols+` FROM controllers ORDER BY title`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanCtrl)
}

func (s *Store) SaveController(ctx context.Context, c Controller, user string) error {
	_, err := s.DB.Exec(ctx, `INSERT INTO controllers (id, type, title, url, username, secret, bridge, enabled, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (id) DO UPDATE SET type=EXCLUDED.type, title=EXCLUDED.title, url=EXCLUDED.url, username=EXCLUDED.username,
		  secret=EXCLUDED.secret, bridge=EXCLUDED.bridge, enabled=EXCLUDED.enabled, updated_by=EXCLUDED.updated_by, updated_at=now()`,
		c.ID, c.Type, c.Title, c.URL, c.Username, c.Secret, c.Bridge, c.Enabled, user)
	return err
}

func (s *Store) DeleteController(ctx context.Context, id string) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM controllers WHERE id=$1`, id)
	return err
}
