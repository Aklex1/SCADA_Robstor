package store

import (
	"context"
	"time"
)

// Charts: temperature over a period, averaged per time bucket (few hundred points whatever the period),
// and on/off intervals of devices (heating, air conditioners) to lay under the curves.

type Bucket struct {
	TS  time.Time `json:"ts"`
	Avg float64   `json:"avg"`
	Min float64   `json:"min"`
	Max float64   `json:"max"`
}

// Buckets: numeric values of the nodes per bucket of the given size (seconds), plus the last value before
// «from» as the first point (a steady sensor logs nothing for hours).
func (s *Store) Buckets(ctx context.Context, ids []string, from, to time.Time, bucketSec int) (map[string][]Bucket, error) {
	out := map[string][]Bucket{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.DB.Query(ctx, `
		SELECT node_id, to_timestamp(floor(extract(epoch FROM ts) / $4) * $4) AS b, avg(num), min(num), max(num)
		FROM state_log
		WHERE node_id = ANY($1) AND ts >= $2 AND ts <= $3 AND num IS NOT NULL
		GROUP BY node_id, b ORDER BY node_id, b`, ids, from, to, bucketSec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var b Bucket
		if err := rows.Scan(&id, &b.TS, &b.Avg, &b.Min, &b.Max); err != nil {
			return nil, err
		}
		out[id] = append(out[id], b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// the value in force at «from»
	for _, id := range ids {
		var v float64
		var ts time.Time
		err := s.DB.QueryRow(ctx, `SELECT ts, num FROM state_log WHERE node_id=$1 AND ts < $2 AND num IS NOT NULL ORDER BY ts DESC LIMIT 1`,
			id, from).Scan(&ts, &v)
		if err != nil {
			continue
		}
		out[id] = append([]Bucket{{TS: from, Avg: v, Min: v, Max: v}}, out[id]...)
	}
	return out, nil
}

type Change struct {
	TS    time.Time `json:"ts"`
	Value string    `json:"value"`
}

// Changes: the state changes of a node in the period, the first one being the state in force at «from».
func (s *Store) Changes(ctx context.Context, id string, from, to time.Time) ([]Change, error) {
	var out []Change
	var c Change
	if err := s.DB.QueryRow(ctx, `SELECT ts, value FROM state_log WHERE node_id=$1 AND ts < $2 ORDER BY ts DESC LIMIT 1`, id, from).
		Scan(&c.TS, &c.Value); err == nil {
		c.TS = from
		out = append(out, c)
	}
	rows, err := s.DB.Query(ctx, `SELECT ts, value FROM state_log WHERE node_id=$1 AND ts >= $2 AND ts <= $3 ORDER BY ts LIMIT 20000`, id, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		if err := rows.Scan(&c.TS, &c.Value); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
