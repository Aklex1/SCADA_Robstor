package store

import (
	"context"
	"encoding/json"
	"time"
)

// auto_log: the decisions of the scenarios (regulators) over time — temperature, setpoint, thresholds,
// what the scenario decided and why, and the state of every output — for debugging the regulation.

type AutoLogRow struct {
	TS       time.Time       `json:"ts"`
	AutoID   int64           `json:"auto_id"`
	Name     string          `json:"name"`
	Type     string          `json:"type"`
	Location string          `json:"location"`
	Data     json.RawMessage `json:"data"`
}

func (s *Store) InsertAutoLog(ctx context.Context, ts time.Time, autoID int64, name, typ, location string, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO auto_log (ts, auto_id, name, type, location, data) VALUES ($1,$2,$3,$4,$5,$6)`,
		ts, autoID, name, typ, location, b)
	return err
}

func (s *Store) AutoLog(ctx context.Context, location string, from, to time.Time) ([]AutoLogRow, error) {
	rows, err := s.DB.Query(ctx, `SELECT ts, auto_id, name, type, location, data FROM auto_log
		WHERE location=$1 AND ts >= $2 AND ts <= $3 ORDER BY ts LIMIT 200000`, location, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AutoLogRow
	for rows.Next() {
		var r AutoLogRow
		if err := rows.Scan(&r.TS, &r.AutoID, &r.Name, &r.Type, &r.Location, &r.Data); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) PruneAutoLog(ctx context.Context, before time.Time) {
	_, _ = s.DB.Exec(ctx, `DELETE FROM auto_log WHERE ts < $1`, before)
}

type StateRow struct {
	TS     time.Time
	NodeID string
	Value  string
	Num    *float64
}

// StateLog: every state change of the nodes in the period (for the analysis export).
func (s *Store) StateLog(ctx context.Context, ids []string, from, to time.Time) ([]StateRow, error) {
	rows, err := s.DB.Query(ctx, `SELECT ts, node_id, value, num FROM state_log
		WHERE node_id = ANY($1) AND ts >= $2 AND ts <= $3 ORDER BY ts LIMIT 500000`, ids, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StateRow
	for rows.Next() {
		var r StateRow
		if err := rows.Scan(&r.TS, &r.NodeID, &r.Value, &r.Num); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
