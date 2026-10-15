package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type TgUser struct {
	ChatID     int64      `json:"chat_id"`
	Name       string     `json:"name"`
	Locations  []string   `json:"locations"`
	CanControl bool       `json:"can_control"`
	Notify     bool       `json:"notify"`
	Active     bool       `json:"active"`
	CreatedAt  time.Time  `json:"created_at"`
	LastSeen   *time.Time `json:"last_seen"`
	Topic      int64      `json:"topic"` // forum topic of a group for notifications (0 = «Общее»)
	// group chat: only these Telegram users (username without @, or numeric user id) may switch; empty = everyone
	Controllers []string `json:"controllers"`
	// Super: the sender is one of the bot's full-access people (set per message, not stored)
	Super bool `json:"-"`
}

const tgCols = `chat_id, name, locations, can_control, notify, active, created_at, last_seen, topic, controllers`

func scanTg(r pgx.CollectableRow) (TgUser, error) {
	var u TgUser
	return u, r.Scan(&u.ChatID, &u.Name, &u.Locations, &u.CanControl, &u.Notify, &u.Active, &u.CreatedAt, &u.LastSeen, &u.Topic, &u.Controllers)
}

func (s *Store) TgUsers(ctx context.Context) ([]TgUser, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+tgCols+` FROM tg_users ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanTg)
}

// TgUser returns (user, true) for an active whitelisted chat.
func (s *Store) TgUser(ctx context.Context, chat int64) (TgUser, bool, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+tgCols+` FROM tg_users WHERE chat_id=$1 AND active`, chat)
	if err != nil {
		return TgUser{}, false, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, scanTg)
	if errors.Is(err, pgx.ErrNoRows) {
		return TgUser{}, false, nil
	}
	return u, err == nil, err
}

func (s *Store) SaveTgUser(ctx context.Context, u TgUser) (TgUser, error) {
	if u.Locations == nil {
		u.Locations = []string{}
	}
	if u.Controllers == nil {
		u.Controllers = []string{}
	}
	for i, c := range u.Controllers {
		u.Controllers[i] = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(c), "@"))
	}
	rows, err := s.DB.Query(ctx, `INSERT INTO tg_users (chat_id, name, locations, can_control, notify, active, topic, controllers)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		ON CONFLICT (chat_id) DO UPDATE SET name=EXCLUDED.name, locations=EXCLUDED.locations,
		  can_control=EXCLUDED.can_control, notify=EXCLUDED.notify, active=EXCLUDED.active, topic=EXCLUDED.topic,
		  controllers=EXCLUDED.controllers
		RETURNING `+tgCols, u.ChatID, u.Name, u.Locations, u.CanControl, u.Notify, u.Active, u.Topic, u.Controllers)
	if err != nil {
		return TgUser{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanTg)
}

func (s *Store) DeleteTgUser(ctx context.Context, chat int64) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM tg_users WHERE chat_id=$1`, chat)
	return err
}

func (s *Store) TouchTgUser(ctx context.Context, chat int64) {
	_, _ = s.DB.Exec(ctx, `UPDATE tg_users SET last_seen=now() WHERE chat_id=$1`, chat)
}
