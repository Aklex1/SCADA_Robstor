// Package store is the PostgreSQL persistence layer.
package store

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type Store struct {
	DB  *pgxpool.Pool
	log *slog.Logger

	stateCh chan stateRow
}

type stateRow struct {
	ts     time.Time
	nodeID string
	value  string
	num    *float64
}

func Open(ctx context.Context, dsn string, log *slog.Logger) (*Store, error) {
	var pool *pgxpool.Pool
	var err error
	// the DB may still be starting (docker compose / local pg_ctl): retry for ~60 s
	for i := 0; i < 30; i++ {
		pool, err = pgxpool.New(ctx, dsn)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				break
			}
			pool.Close()
		}
		log.Warn("database not ready, retrying", "err", err)
		time.Sleep(2 * time.Second)
	}
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	s := &Store{DB: pool, log: log, stateCh: make(chan stateRow, 4096)}
	go s.stateWriter()
	return s, nil
}

// ---------------------------------------------------------------- journal

type JournalEntry struct {
	ID       int64           `json:"id"`
	TS       time.Time       `json:"ts"`
	Level    string          `json:"level"`
	Category string          `json:"category"`
	Username string          `json:"username"`
	Source   string          `json:"source"`
	NodeID   string          `json:"node_id"`
	Location string          `json:"location"`
	Message  string          `json:"message"`
	Data     json.RawMessage `json:"data,omitempty"`
}

func (s *Store) Journal(ctx context.Context, e JournalEntry) (JournalEntry, error) {
	if e.Level == "" {
		e.Level = "info"
	}
	var data any
	if len(e.Data) > 0 {
		data = e.Data
	}
	err := s.DB.QueryRow(ctx, `INSERT INTO journal (level, category, username, source, node_id, location, message, data)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id, ts`,
		e.Level, e.Category, e.Username, e.Source, e.NodeID, e.Location, e.Message, data).Scan(&e.ID, &e.TS)
	return e, err
}

type JournalFilter struct {
	Limit    int
	BeforeID int64
	Category string
	NodeID   string
	Location string
	Level    string
	Search   string
}

func (s *Store) ListJournal(ctx context.Context, f JournalFilter) ([]JournalEntry, error) {
	if f.Limit <= 0 || f.Limit > 1000 {
		f.Limit = 200
	}
	q := `SELECT id, ts, level, category, username, source, node_id, location, message, data FROM journal WHERE true`
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		q += fmt.Sprintf(" AND "+cond, len(args))
	}
	if f.BeforeID > 0 {
		add("id < $%d", f.BeforeID)
	}
	if f.Category != "" {
		add("category = $%d", f.Category)
	}
	if f.NodeID != "" {
		add("node_id = $%d", f.NodeID)
	}
	if f.Location != "" {
		add("location = $%d", f.Location)
	}
	if f.Level != "" {
		add("level = $%d", f.Level)
	}
	if f.Search != "" {
		add("(message ILIKE '%%' || $%[1]d || '%%' OR username ILIKE '%%' || $%[1]d || '%%')", f.Search)
	}
	args = append(args, f.Limit)
	q += fmt.Sprintf(" ORDER BY id DESC LIMIT $%d", len(args))
	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (JournalEntry, error) {
		var e JournalEntry
		var data []byte
		err := r.Scan(&e.ID, &e.TS, &e.Level, &e.Category, &e.Username, &e.Source, &e.NodeID, &e.Location, &e.Message, &data)
		e.Data = data
		return e, err
	})
}

// ---------------------------------------------------------------- state log / runtime

// LogState is non-blocking: rows are written by a background batch writer.
func (s *Store) LogState(ts time.Time, nodeID, value string, num *float64) {
	select {
	case s.stateCh <- stateRow{ts, nodeID, value, num}:
	default:
		s.log.Warn("state_log queue full, dropping", "node", nodeID)
	}
}

func (s *Store) stateWriter() {
	batch := make([]stateRow, 0, 256)
	tick := time.NewTicker(2 * time.Second)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		rows := make([][]any, len(batch))
		for i, r := range batch {
			rows[i] = []any{r.ts, r.nodeID, r.value, r.num}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_, err := s.DB.CopyFrom(ctx, pgx.Identifier{"state_log"}, []string{"ts", "node_id", "value", "num"}, pgx.CopyFromRows(rows))
		cancel()
		if err != nil {
			s.log.Error("state_log write", "err", err)
		}
		batch = batch[:0]
	}
	for {
		select {
		case r := <-s.stateCh:
			batch = append(batch, r)
			if len(batch) >= 256 {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

type RuntimeDelta struct {
	NodeID, Location, System, Kind string
	Seconds                        int64
	Starts                         int
}

func (s *Store) AddRuntime(ctx context.Context, day time.Time, deltas []RuntimeDelta) error {
	b := &pgx.Batch{}
	for _, d := range deltas {
		b.Queue(`INSERT INTO runtime_daily (day, node_id, location, system, kind, on_seconds, starts)
			VALUES ($1,$2,$3,$4,$5,$6,$7)
			ON CONFLICT (day, node_id) DO UPDATE SET on_seconds = runtime_daily.on_seconds + EXCLUDED.on_seconds,
			                                         starts = runtime_daily.starts + EXCLUDED.starts`,
			day.Format("2006-01-02"), d.NodeID, d.Location, d.System, d.Kind, d.Seconds, d.Starts)
	}
	return s.DB.SendBatch(ctx, b).Close()
}

type RuntimeRow struct {
	Key      string  `json:"key"`
	Hours    float64 `json:"hours"`
	Starts   int64   `json:"starts"`
	Nodes    int64   `json:"nodes"`
	NodeDays int64   `json:"node_days"` // node × day records: hours / node_days = average per node per day
	Day      string  `json:"day,omitempty"`
}

// RuntimeSince: first day with runtime data (accounting starts with the first SCADA run).
func (s *Store) RuntimeSince(ctx context.Context) (*time.Time, error) {
	var d *time.Time
	err := s.DB.QueryRow(ctx, `SELECT min(day) FROM runtime_daily`).Scan(&d)
	return d, err
}

// Runtime aggregates runtime_daily. group: system | location | node | day.
func (s *Store) Runtime(ctx context.Context, from, to time.Time, group, location, system string) ([]RuntimeRow, error) {
	col := map[string]string{"system": "system", "location": "location", "node": "node_id", "day": "to_char(day,'YYYY-MM-DD')"}[group]
	if col == "" {
		col = "system"
	}
	q := fmt.Sprintf(`SELECT %s AS k, SUM(on_seconds)/3600.0, SUM(starts), COUNT(DISTINCT node_id), COUNT(*)
		FROM runtime_daily WHERE day BETWEEN $1 AND $2
		AND ($3 = '' OR location = $3) AND ($4 = '' OR system = $4)
		GROUP BY k ORDER BY k`, col)
	rows, err := s.DB.Query(ctx, q, from.Format("2006-01-02"), to.Format("2006-01-02"), location, system)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (RuntimeRow, error) {
		var x RuntimeRow
		return x, r.Scan(&x.Key, &x.Hours, &x.Starts, &x.Nodes, &x.NodeDays)
	})
}

type HistoryPoint struct {
	TS    time.Time `json:"ts"`
	Value string    `json:"value"`
	Num   *float64  `json:"num,omitempty"`
}

func (s *Store) History(ctx context.Context, nodeID string, from, to time.Time, limit int) ([]HistoryPoint, error) {
	if limit <= 0 || limit > 20000 {
		limit = 5000
	}
	rows, err := s.DB.Query(ctx, `SELECT ts, value, num FROM state_log WHERE node_id=$1 AND ts BETWEEN $2 AND $3 ORDER BY ts LIMIT $4`,
		nodeID, from, to, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (HistoryPoint, error) {
		var p HistoryPoint
		return p, r.Scan(&p.TS, &p.Value, &p.Num)
	})
}

// ---------------------------------------------------------------- alarms

type Alarm struct {
	ID        int64      `json:"id"`
	Code      string     `json:"code"`
	Severity  string     `json:"severity"`
	NodeID    string     `json:"node_id"`
	Location  string     `json:"location"`
	Message   string     `json:"message"`
	RaisedAt  time.Time  `json:"raised_at"`
	ClearedAt *time.Time `json:"cleared_at"`
	AckedAt   *time.Time `json:"acked_at"`
	AckedBy   *string    `json:"acked_by"`
}

const alarmCols = `id, code, severity, node_id, location, message, raised_at, cleared_at, acked_at, acked_by`

func scanAlarm(r pgx.CollectableRow) (Alarm, error) {
	var a Alarm
	return a, r.Scan(&a.ID, &a.Code, &a.Severity, &a.NodeID, &a.Location, &a.Message, &a.RaisedAt, &a.ClearedAt, &a.AckedAt, &a.AckedBy)
}

func (s *Store) RaiseAlarm(ctx context.Context, a Alarm) (Alarm, error) {
	err := s.DB.QueryRow(ctx, `INSERT INTO alarms (code, severity, node_id, location, message) VALUES ($1,$2,$3,$4,$5)
		RETURNING id, raised_at`, a.Code, a.Severity, a.NodeID, a.Location, a.Message).Scan(&a.ID, &a.RaisedAt)
	return a, err
}

func (s *Store) ClearAlarm(ctx context.Context, id int64) (Alarm, error) {
	rows, err := s.DB.Query(ctx, `UPDATE alarms SET cleared_at = now() WHERE id=$1 RETURNING `+alarmCols, id)
	if err != nil {
		return Alarm{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanAlarm)
}

func (s *Store) AckAlarm(ctx context.Context, id int64, user string) (Alarm, error) {
	rows, err := s.DB.Query(ctx, `UPDATE alarms SET acked_at = now(), acked_by=$2 WHERE id=$1 AND acked_at IS NULL RETURNING `+alarmCols, id, user)
	if err != nil {
		return Alarm{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanAlarm)
}

// OpenAlarms: not cleared, or cleared but not yet acknowledged (standard SCADA alarm list).
func (s *Store) OpenAlarms(ctx context.Context) ([]Alarm, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+alarmCols+` FROM alarms WHERE cleared_at IS NULL OR acked_at IS NULL ORDER BY raised_at DESC`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAlarm)
}

// AlarmsSince: alarms raised after t (newest first).
func (s *Store) AlarmsSince(ctx context.Context, t time.Time) ([]Alarm, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+alarmCols+` FROM alarms WHERE raised_at >= $1 ORDER BY raised_at`, t)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAlarm)
}

func (s *Store) AlarmHistory(ctx context.Context, limit int) ([]Alarm, error) {
	if limit <= 0 || limit > 2000 {
		limit = 300
	}
	rows, err := s.DB.Query(ctx, `SELECT `+alarmCols+` FROM alarms ORDER BY raised_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanAlarm)
}

// ---------------------------------------------------------------- modes / settings

func (s *Store) Modes(ctx context.Context) (map[string]bool, error) {
	rows, err := s.DB.Query(ctx, `SELECT node_id, auto FROM node_modes`)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for rows.Next() {
		var id string
		var auto bool
		if err := rows.Scan(&id, &auto); err != nil {
			return nil, err
		}
		out[id] = auto
	}
	return out, rows.Err()
}

func (s *Store) SetModes(ctx context.Context, ids []string, auto bool, user string) error {
	b := &pgx.Batch{}
	for _, id := range ids {
		b.Queue(`INSERT INTO node_modes (node_id, auto, updated_by) VALUES ($1,$2,$3)
			ON CONFLICT (node_id) DO UPDATE SET auto=EXCLUDED.auto, updated_by=EXCLUDED.updated_by, updated_at=now()`, id, auto, user)
	}
	return s.DB.SendBatch(ctx, b).Close()
}

func (s *Store) GetSetting(ctx context.Context, key string, dst any) (bool, error) {
	var raw []byte
	err := s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, dst)
}

func (s *Store) SetSetting(ctx context.Context, key string, v any, user string) error {
	raw, _ := json.Marshal(v)
	_, err := s.DB.Exec(ctx, `INSERT INTO settings (key, value, updated_by) VALUES ($1,$2,$3)
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value, updated_by=EXCLUDED.updated_by, updated_at=now()`, key, raw, user)
	return err
}

func (s *Store) SettingsWithPrefix(ctx context.Context, prefix string) (map[string]json.RawMessage, error) {
	rows, err := s.DB.Query(ctx, `SELECT key, value FROM settings WHERE key LIKE $1 || '%'`, prefix)
	if err != nil {
		return nil, err
	}
	out := map[string]json.RawMessage{}
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- schedules

type Schedule struct {
	ID        int64     `json:"id"`
	NodeID    string    `json:"node_id"`
	Enabled   bool      `json:"enabled"`
	Days      int       `json:"days"`
	OnTime    string    `json:"on_time"`
	OffTime   string    `json:"off_time"`
	Note      string    `json:"note"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

const schedCols = `id, node_id, enabled, days, on_time, off_time, note, created_by, created_at`

func scanSched(r pgx.CollectableRow) (Schedule, error) {
	var x Schedule
	return x, r.Scan(&x.ID, &x.NodeID, &x.Enabled, &x.Days, &x.OnTime, &x.OffTime, &x.Note, &x.CreatedBy, &x.CreatedAt)
}

func (s *Store) Schedules(ctx context.Context, nodeID string) ([]Schedule, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+schedCols+` FROM schedules WHERE ($1='' OR node_id=$1) ORDER BY node_id, on_time`, nodeID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanSched)
}

func (s *Store) SaveSchedule(ctx context.Context, x Schedule) (Schedule, error) {
	var rows pgx.Rows
	var err error
	if x.ID == 0 {
		rows, err = s.DB.Query(ctx, `INSERT INTO schedules (node_id, enabled, days, on_time, off_time, note, created_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING `+schedCols, x.NodeID, x.Enabled, x.Days, x.OnTime, x.OffTime, x.Note, x.CreatedBy)
	} else {
		rows, err = s.DB.Query(ctx, `UPDATE schedules SET enabled=$2, days=$3, on_time=$4, off_time=$5, note=$6 WHERE id=$1 RETURNING `+schedCols,
			x.ID, x.Enabled, x.Days, x.OnTime, x.OffTime, x.Note)
	}
	if err != nil {
		return Schedule{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanSched)
}

func (s *Store) DeleteSchedule(ctx context.Context, id int64) (Schedule, error) {
	rows, err := s.DB.Query(ctx, `DELETE FROM schedules WHERE id=$1 RETURNING `+schedCols, id)
	if err != nil {
		return Schedule{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanSched)
}

// ---------------------------------------------------------------- users

type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	FullName    string     `json:"full_name"`
	Role        string     `json:"role"`
	Active      bool       `json:"active"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLogin   *time.Time `json:"last_login"`
	CreatedBy   string     `json:"created_by"`
	PwSetBy     string     `json:"password_set_by"`
	PwSetAt     *time.Time `json:"password_set_at"`
	Locations   []string   `json:"locations"`      // scope for location_admin / user / viewer / tablet
	Systems     []string   `json:"systems"`        // control rights by system inside the locations; empty = all
	MustChange  bool       `json:"must_change_pw"` // password set by an admin: change it on the next login
	Voice       bool       `json:"voice"`          // voice assistant allowed for this user
	Failed      int        `json:"failed_logins"`
	LockedUntil *time.Time `json:"locked_until"`
	Prefs       UserPrefs  `json:"prefs"`
	Hash        string     `json:"-"`
}

// Locked reports an active lockout after too many wrong passwords.
func (u User) Locked() bool { return u.LockedUntil != nil && u.LockedUntil.After(time.Now()) }

// UserPrefs: personal interface of a user (never affects others).
type UserPrefs struct {
	Onboarded bool              `json:"onboarded"`
	Locations []string          `json:"locations"` // tabs the user chose to see (subset of allowed)
	Favorites []string          `json:"favorites"` // pinned locations, shown first
	Devices   []string          `json:"devices"`   // "Мои приборы" (role user)
	Aliases   map[string]string `json:"aliases"`   // node id -> personal display name
	TourDone  bool              `json:"tour_done"` // guided tour finished or skipped
	// alarm favorites: pop-up that must be acknowledged
	AlarmWatch    []string `json:"alarm_watch"`    // node ids
	AlarmCritical bool     `json:"alarm_critical"` // every critical alarm in my locations
	DecorOff      bool     `json:"decor_off"`      // seasonal decoration switched off
}

const userCols = `id, username, full_name, role, active, created_at, last_login, created_by, password_set_by, password_set_at, locations, prefs, password_hash,
	systems, must_change_pw, failed_logins, locked_until, voice`

func scanUser(r pgx.CollectableRow) (User, error) {
	var u User
	var prefs []byte
	err := r.Scan(&u.ID, &u.Username, &u.FullName, &u.Role, &u.Active, &u.CreatedAt, &u.LastLogin, &u.CreatedBy, &u.PwSetBy, &u.PwSetAt, &u.Locations, &prefs, &u.Hash,
		&u.Systems, &u.MustChange, &u.Failed, &u.LockedUntil, &u.Voice)
	if err == nil {
		_ = json.Unmarshal(prefs, &u.Prefs)
	}
	if u.Locations == nil {
		u.Locations = []string{}
	}
	if u.Systems == nil {
		u.Systems = []string{}
	}
	return u, err
}

func (s *Store) SavePrefs(ctx context.Context, id int64, p UserPrefs) error {
	raw, _ := json.Marshal(p)
	_, err := s.DB.Exec(ctx, `UPDATE users SET prefs=$2 WHERE id=$1`, id, raw)
	return err
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+userCols+` FROM users WHERE id=$1`, id)
	if err != nil {
		return User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanUser)
}

func (s *Store) UserByName(ctx context.Context, name string) (User, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+userCols+` FROM users WHERE username=$1`, name)
	if err != nil {
		return User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanUser)
}

func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanUser)
}

func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	return n, s.DB.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
}

func (s *Store) CreateUser(ctx context.Context, u User) (User, error) {
	if u.Locations == nil {
		u.Locations = []string{}
	}
	if u.Systems == nil {
		u.Systems = []string{}
	}
	rows, err := s.DB.Query(ctx, `INSERT INTO users (username, full_name, password_hash, role, active, created_by, password_set_by, password_set_at, locations, systems, must_change_pw, voice)
		VALUES ($1,$2,$3,$4,$5,$6,$7,now(),$8,$9,$10,$11) RETURNING `+userCols,
		u.Username, u.FullName, u.Hash, u.Role, u.Active, u.CreatedBy, u.PwSetBy, u.Locations, u.Systems, u.MustChange, u.Voice)
	if err != nil {
		return User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanUser)
}

func (s *Store) UpdateUser(ctx context.Context, u User) (User, error) {
	if u.Locations == nil {
		u.Locations = []string{}
	}
	if u.Systems == nil {
		u.Systems = []string{}
	}
	rows, err := s.DB.Query(ctx, `UPDATE users SET full_name=$2, role=$3, active=$4,
		password_hash   = CASE WHEN $5 = '' THEN password_hash ELSE $5 END,
		password_set_by = CASE WHEN $5 = '' THEN password_set_by ELSE $6 END,
		password_set_at = CASE WHEN $5 = '' THEN password_set_at ELSE now() END,
		must_change_pw  = CASE WHEN $5 = '' THEN must_change_pw ELSE $9 END,
		locations = $7, systems = $8, voice = $10
		WHERE id=$1 RETURNING `+userCols,
		u.ID, u.FullName, u.Role, u.Active, u.Hash, u.PwSetBy, u.Locations, u.Systems, u.MustChange, u.Voice)
	if err != nil {
		return User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanUser)
}

func (s *Store) DeleteUser(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, `DELETE FROM users WHERE id=$1`, id)
	return err
}

// TouchLogin: successful login resets the wrong-password counter.
func (s *Store) TouchLogin(ctx context.Context, id int64) {
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_login=now(), failed_logins=0, locked_until=NULL WHERE id=$1`, id)
}

// LoginFailed counts a wrong password; after max attempts the account is locked for lock.
// Returns the lock end (nil if not locked by this attempt).
func (s *Store) LoginFailed(ctx context.Context, id int64, max int, lock time.Duration) (*time.Time, error) {
	var until *time.Time
	err := s.DB.QueryRow(ctx, `UPDATE users SET failed_logins = failed_logins + 1,
		locked_until = CASE WHEN failed_logins + 1 >= $2 THEN now() + make_interval(secs => $3) ELSE locked_until END
		WHERE id=$1 RETURNING CASE WHEN failed_logins >= $2 THEN locked_until END`, id, max, lock.Seconds()).Scan(&until)
	return until, err
}

func (s *Store) Unlock(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET failed_logins=0, locked_until=NULL WHERE id=$1`, id)
	return err
}

// SetOwnPassword: the user changed the password himself — the "must change" flag is cleared.
func (s *Store) SetOwnPassword(ctx context.Context, id int64, hash string) error {
	_, err := s.DB.Exec(ctx, `UPDATE users SET password_hash=$2, password_set_by=username, password_set_at=now(), must_change_pw=FALSE WHERE id=$1`, id, hash)
	return err
}

type LoginRecord struct {
	ID        int64     `json:"id"`
	TS        time.Time `json:"ts"`
	Username  string    `json:"username"`
	IP        string    `json:"ip"`
	UserAgent string    `json:"user_agent"`
	OK        bool      `json:"ok"`
	Reason    string    `json:"reason"`
}

func (s *Store) LogLogin(ctx context.Context, x LoginRecord) {
	if len(x.UserAgent) > 300 {
		x.UserAgent = x.UserAgent[:300]
	}
	if len(x.Username) > 100 {
		x.Username = x.Username[:100]
	}
	_, _ = s.DB.Exec(ctx, `INSERT INTO login_log (username, ip, user_agent, ok, reason) VALUES ($1,$2,$3,$4,$5)`,
		x.Username, x.IP, x.UserAgent, x.OK, x.Reason)
}

// Logins: newest first; filters by user / ip substring / failures only.
func (s *Store) Logins(ctx context.Context, user, ip string, failedOnly bool, limit int) ([]LoginRecord, error) {
	rows, err := s.DB.Query(ctx, `SELECT id, ts, username, ip, user_agent, ok, reason FROM login_log
		WHERE ($1 = '' OR username = $1) AND ($2 = '' OR ip LIKE '%' || $2 || '%') AND (NOT $3 OR NOT ok)
		ORDER BY ts DESC LIMIT $4`, user, ip, failedOnly, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[LoginRecord])
}
