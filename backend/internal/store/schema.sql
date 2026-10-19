-- Idempotent schema; applied on every start.

CREATE TABLE IF NOT EXISTS users (
    id            BIGSERIAL PRIMARY KEY,
    username      TEXT NOT NULL UNIQUE,
    full_name     TEXT NOT NULL DEFAULT '',
    password_hash TEXT NOT NULL,
    role          TEXT NOT NULL CHECK (role IN ('admin', 'operator', 'viewer')),
    active        BOOLEAN NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_login    TIMESTAMPTZ
);

-- roles v2: admin | building_admin | location_admin | user | viewer (+ scope: locations)
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_role_check;
UPDATE users SET role = 'building_admin' WHERE role = 'operator';
-- + tablet (wall tablet of one location, PIN login)
ALTER TABLE users ADD CONSTRAINT users_role_check CHECK (role IN ('admin', 'building_admin', 'location_admin', 'user', 'viewer', 'tablet'));
ALTER TABLE users ADD COLUMN IF NOT EXISTS locations TEXT[] NOT NULL DEFAULT '{}'; -- allowed locations (location_admin, user, viewer)
ALTER TABLE users ADD COLUMN IF NOT EXISTS prefs JSONB NOT NULL DEFAULT '{}';     -- personal UI: chosen locations/devices, favorites, aliases

-- who set the current password and when (admin on create/reset, or the user himself)
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_set_by TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS password_set_at TIMESTAMPTZ;
ALTER TABLE users ADD COLUMN IF NOT EXISTS created_by TEXT NOT NULL DEFAULT '';

-- login security + per-system rights (empty = all systems of the allowed locations)
ALTER TABLE users ADD COLUMN IF NOT EXISTS systems TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE users ADD COLUMN IF NOT EXISTS must_change_pw BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE users ADD COLUMN IF NOT EXISTS voice BOOLEAN NOT NULL DEFAULT FALSE; -- voice assistant «Робин» allowed
ALTER TABLE users ADD COLUMN IF NOT EXISTS failed_logins INT NOT NULL DEFAULT 0;
ALTER TABLE users ADD COLUMN IF NOT EXISTS locked_until TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS login_log (
    id         BIGSERIAL PRIMARY KEY,
    ts         TIMESTAMPTZ NOT NULL DEFAULT now(),
    username   TEXT NOT NULL,
    ip         TEXT NOT NULL DEFAULT '',
    user_agent TEXT NOT NULL DEFAULT '',
    ok         BOOLEAN NOT NULL,
    reason     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS login_log_ts ON login_log (ts DESC);

-- Operator journal + system log: every command, mode change, login, alarm, config change.
CREATE TABLE IF NOT EXISTS journal (
    id        BIGSERIAL PRIMARY KEY,
    ts        TIMESTAMPTZ NOT NULL DEFAULT now(),
    level     TEXT NOT NULL,            -- info | warning | error
    category  TEXT NOT NULL,            -- command | mode | schedule | alarm | auth | system | config
    username  TEXT NOT NULL DEFAULT '',
    source    TEXT NOT NULL DEFAULT '', -- ui | schedule | auto | system
    node_id   TEXT NOT NULL DEFAULT '',
    location  TEXT NOT NULL DEFAULT '',
    message   TEXT NOT NULL,
    data      JSONB
);
CREATE INDEX IF NOT EXISTS journal_ts ON journal (ts DESC);
CREATE INDEX IF NOT EXISTS journal_node ON journal (node_id, ts DESC);

CREATE TABLE IF NOT EXISTS alarms (
    id         BIGSERIAL PRIMARY KEY,
    code       TEXT NOT NULL,           -- stable key, e.g. offline:<node>, rule:<node>
    severity   TEXT NOT NULL,
    node_id    TEXT NOT NULL DEFAULT '',
    location   TEXT NOT NULL DEFAULT '',
    message    TEXT NOT NULL,
    raised_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    cleared_at TIMESTAMPTZ,
    acked_at   TIMESTAMPTZ,
    acked_by   TEXT
);
CREATE INDEX IF NOT EXISTS alarms_active ON alarms (cleared_at, acked_at);

-- Every value change of every node (history / trends / audit).
CREATE TABLE IF NOT EXISTS state_log (
    id      BIGSERIAL PRIMARY KEY,
    ts      TIMESTAMPTZ NOT NULL DEFAULT now(),
    node_id TEXT NOT NULL,
    value   TEXT NOT NULL,
    num     DOUBLE PRECISION
);
CREATE INDEX IF NOT EXISTS state_log_node ON state_log (node_id, ts DESC);

-- Runtime (наработка) per node per day: basis for energy-saving audit.
CREATE TABLE IF NOT EXISTS runtime_daily (
    day        DATE NOT NULL,
    node_id    TEXT NOT NULL,
    location   TEXT NOT NULL,
    system     TEXT NOT NULL,
    kind       TEXT NOT NULL,
    on_seconds BIGINT NOT NULL DEFAULT 0,
    starts     INT NOT NULL DEFAULT 0,
    PRIMARY KEY (day, node_id)
);

-- Auto/manual mode per node (true = auto).
CREATE TABLE IF NOT EXISTS node_modes (
    node_id    TEXT PRIMARY KEY,
    auto       BOOLEAN NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Weekly schedules for auto mode. days: bitmask Mon=1 .. Sun=64.
CREATE TABLE IF NOT EXISTS schedules (
    id         BIGSERIAL PRIMARY KEY,
    node_id    TEXT NOT NULL,
    enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    days       INT NOT NULL,
    on_time    TEXT NOT NULL,   -- HH:MM
    off_time   TEXT NOT NULL,   -- HH:MM (may be < on_time: crosses midnight)
    note       TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS schedules_node ON schedules (node_id);

-- Telegram bot whitelist: who may use the bot and for which locations.
CREATE TABLE IF NOT EXISTS tg_users (
    chat_id     BIGINT PRIMARY KEY,
    name        TEXT NOT NULL DEFAULT '',
    locations   TEXT[] NOT NULL DEFAULT '{}',
    can_control BOOLEAN NOT NULL DEFAULT TRUE,
    notify      BOOLEAN NOT NULL DEFAULT TRUE,   -- receive alarm notifications
    active      BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen   TIMESTAMPTZ
);

-- Admin device registry on top of plant.yaml: added devices and overrides
-- (rename, move to another zone/segment, order, hide, delete) of YAML devices.
CREATE TABLE IF NOT EXISTS devices (
    full_id    TEXT PRIMARY KEY,
    source     TEXT NOT NULL CHECK (source IN ('yaml', 'user')),
    spec       JSONB NOT NULL,          -- config.Override
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Automation scenarios (engine in core/automation.go): type + inputs + outputs + params.
CREATE TABLE IF NOT EXISTS automations (
    id         BIGSERIAL PRIMARY KEY,
    spec       JSONB NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Building structure edits on top of plant.yaml: floors / locations / segments (config.StructOverride).
CREATE TABLE IF NOT EXISTS structure (
    kind       TEXT NOT NULL,
    id         TEXT NOT NULL,
    spec       JSONB NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, id)
);

-- Field controllers (drivers). id = driver name used in device refs (e.g. "ha:office", "heating").
-- Secrets (HA token, MQTT password) are AES-GCM encrypted (internal/secret).
CREATE TABLE IF NOT EXISTS controllers (
    id         TEXT PRIMARY KEY,
    type       TEXT NOT NULL,          -- ha | jethub_mqtt | kitchen_vent
    title      TEXT NOT NULL,
    url        TEXT NOT NULL,
    username   TEXT NOT NULL DEFAULT '',
    secret     TEXT NOT NULL DEFAULT '', -- encrypted
    bridge     BOOLEAN NOT NULL DEFAULT FALSE, -- jethub_mqtt: SCADA heating/Modbus bridge present
    enabled    BOOLEAN NOT NULL DEFAULT TRUE,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Key/value settings: segment control locks, secrets generated at first start.
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT PRIMARY KEY,
    value      JSONB NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE tg_users ADD COLUMN IF NOT EXISTS topic BIGINT NOT NULL DEFAULT 0; -- forum topic of a group (0 = «Общее»)
ALTER TABLE tg_users ADD COLUMN IF NOT EXISTS controllers TEXT[] NOT NULL DEFAULT '{}'; -- group: Telegram usernames allowed to switch (empty = everyone of the chat)
-- decisions of the scenarios (regulators) for debugging and analysis: on every change and every 5 min
CREATE TABLE IF NOT EXISTS auto_log (
    id       BIGSERIAL PRIMARY KEY,
    ts       TIMESTAMPTZ NOT NULL DEFAULT now(),
    auto_id  BIGINT NOT NULL,
    name     TEXT NOT NULL,
    type     TEXT NOT NULL,
    location TEXT NOT NULL DEFAULT '',
    data     JSONB NOT NULL
);
CREATE INDEX IF NOT EXISTS auto_log_loc_ts ON auto_log (location, ts);
