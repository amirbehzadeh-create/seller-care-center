-- Human Touch CRM — initial schema (MySQL 8.0+). All DATETIME values are UTC; DATE values are Asia/Tehran calendar days.

CREATE TABLE users (
  id            BIGINT AUTO_INCREMENT PRIMARY KEY,
  username      VARCHAR(64)  NOT NULL,
  display_name  VARCHAR(128) NOT NULL,
  role          VARCHAR(16)  NOT NULL,
  password_hash VARCHAR(255) NOT NULL,
  active        TINYINT(1)   NOT NULL DEFAULT 1,
  created_at    DATETIME     NOT NULL,
  UNIQUE KEY uq_users_username (username)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE sessions (
  token      CHAR(64) NOT NULL PRIMARY KEY,
  user_id    BIGINT   NOT NULL,
  csrf       CHAR(64) NOT NULL,
  expires_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL,
  KEY ix_sessions_user (user_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE settings (
  k VARCHAR(64)  NOT NULL PRIMARY KEY,
  v VARCHAR(255) NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE data_sources (
  id                 BIGINT AUTO_INCREMENT PRIMARY KEY,
  name               VARCHAR(64)  NOT NULL,
  kind               VARCHAR(16)  NOT NULL DEFAULT 'mysql',
  dsn_env            VARCHAR(128) NOT NULL,
  timeout_sec        INT NOT NULL DEFAULT 60,
  max_rows           INT NOT NULL DEFAULT 20000,
  min_interval_sec   INT NOT NULL DEFAULT 300,
  recheck_per_minute INT NOT NULL DEFAULT 20,
  allowed_hours      VARCHAR(16) NOT NULL DEFAULT '',
  active             TINYINT(1) NOT NULL DEFAULT 1,
  note               VARCHAR(255) NOT NULL DEFAULT '',
  last_run_at        DATETIME NULL,
  UNIQUE KEY uq_sources_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE scenarios (
  id                   BIGINT AUTO_INCREMENT PRIMARY KEY,
  code                 VARCHAR(32)  NOT NULL,
  name                 VARCHAR(128) NOT NULL,
  description          TEXT NOT NULL,
  priority             INT NOT NULL DEFAULT 100,
  active               TINYINT(1) NOT NULL DEFAULT 0,
  source_id            BIGINT NULL,
  candidate_sql        MEDIUMTEXT NOT NULL,
  recheck_sql          MEDIUMTEXT NOT NULL,
  params_json          TEXT NOT NULL,
  schedule_kind        VARCHAR(16) NOT NULL DEFAULT 'manual',
  schedule_time        CHAR(5) NOT NULL DEFAULT '10:00',
  schedule_day         TINYINT NOT NULL DEFAULT 15,
  call_script          TEXT NOT NULL,
  signal_ttl_days      INT NOT NULL DEFAULT 0,
  auto_resolve_missing TINYINT(1) NOT NULL DEFAULT 1,
  version              INT NOT NULL DEFAULT 1,
  updated_at           DATETIME NOT NULL,
  updated_by           BIGINT NULL,
  UNIQUE KEY uq_scenarios_code (code)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE scenario_revisions (
  id          BIGINT AUTO_INCREMENT PRIMARY KEY,
  scenario_id BIGINT NOT NULL,
  version     INT NOT NULL,
  snapshot    MEDIUMTEXT NOT NULL,
  changed_by  BIGINT NULL,
  changed_at  DATETIME NOT NULL,
  KEY ix_rev_scenario (scenario_id, version)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE sellers (
  seller_id  BIGINT NOT NULL PRIMARY KEY,
  name       VARCHAR(255) NOT NULL DEFAULT '',
  phone      VARCHAR(64)  NOT NULL DEFAULT '',
  segment    VARCHAR(16)  NOT NULL DEFAULT '',
  updated_at DATETIME NOT NULL,
  KEY ix_sellers_phone (phone),
  KEY ix_sellers_name (name(32))
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE runs (
  id                 BIGINT AUTO_INCREMENT PRIMARY KEY,
  scenario_id        BIGINT NOT NULL,
  scenario_version   INT NOT NULL,
  trigger_kind       VARCHAR(16) NOT NULL,
  status             VARCHAR(16) NOT NULL,
  as_of              DATETIME NOT NULL,
  rows_returned      INT NOT NULL DEFAULT 0,
  sellers_count      INT NOT NULL DEFAULT 0,
  signals_new        INT NOT NULL DEFAULT 0,
  signals_updated    INT NOT NULL DEFAULT 0,
  signals_suppressed INT NOT NULL DEFAULT 0,
  signals_resolved   INT NOT NULL DEFAULT 0,
  cases_new          INT NOT NULL DEFAULT 0,
  error              TEXT NULL,
  started_at         DATETIME NOT NULL,
  finished_at        DATETIME NULL,
  started_by         BIGINT NULL,
  KEY ix_runs_scenario (scenario_id, started_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- A signal = "seller X currently meets scenario Y". Every reason is kept, including suppressed ones.
CREATE TABLE signals (
  id             BIGINT AUTO_INCREMENT PRIMARY KEY,
  seller_id      BIGINT NOT NULL,
  scenario_id    BIGINT NOT NULL,
  first_run_id   BIGINT NULL,
  last_run_id    BIGINT NULL,
  first_seen_at  DATETIME NOT NULL,
  last_seen_at   DATETIME NOT NULL,
  evidence       MEDIUMTEXT NOT NULL,
  status         VARCHAR(16) NOT NULL,   -- open | suppressed | resolved | expired | closed
  was_suppressed TINYINT(1) NOT NULL DEFAULT 0,
  note           VARCHAR(500) NOT NULL DEFAULT '',
  case_id        BIGINT NULL,
  closed_at      DATETIME NULL,
  last_review_at DATETIME NULL,
  open_key       VARCHAR(64) NULL,        -- "<seller>:<scenario>" while open/suppressed, NULL otherwise
  UNIQUE KEY uq_signals_open (open_key),
  KEY ix_signals_seller (seller_id),
  KEY ix_signals_scenario (scenario_id, status),
  KEY ix_signals_case (case_id),
  KEY ix_signals_first_seen (first_seen_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- One open case per seller; all open reasons of the seller attach to it.
CREATE TABLE cases (
  id                  BIGINT AUTO_INCREMENT PRIMARY KEY,
  seller_id           BIGINT NOT NULL,
  status              VARCHAR(16) NOT NULL,   -- open | closed
  outcome             VARCHAR(32) NOT NULL DEFAULT '',
  primary_scenario_id BIGINT NULL,
  priority            INT NOT NULL DEFAULT 100,
  created_at          DATETIME NOT NULL,
  closed_at           DATETIME NULL,
  closed_by           BIGINT NULL,
  close_note          VARCHAR(500) NOT NULL DEFAULT '',
  claimed_by          BIGINT NULL,
  claimed_until       DATETIME NULL,
  open_key            BIGINT NULL,            -- seller_id while open
  UNIQUE KEY uq_cases_open (open_key),
  KEY ix_cases_seller (seller_id),
  KEY ix_cases_status (status)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE call_tasks (
  id            BIGINT AUTO_INCREMENT PRIMARY KEY,
  case_id       BIGINT NOT NULL,
  attempt_no    INT NOT NULL DEFAULT 1,
  status        VARCHAR(16) NOT NULL,      -- pending | done | cancelled
  planned_date  DATE NULL,                 -- NULL while in backlog
  pinned        TINYINT(1) NOT NULL DEFAULT 0,
  not_before    DATE NULL,
  overdue       TINYINT(1) NOT NULL DEFAULT 0,
  overdue_since DATE NULL,
  overdue_count INT NOT NULL DEFAULT 0,
  created_at    DATETIME NOT NULL,
  done_at       DATETIME NULL,
  pending_key   BIGINT NULL,               -- case_id while pending
  UNIQUE KEY uq_tasks_pending (pending_key),
  KEY ix_tasks_plan (status, planned_date),
  KEY ix_tasks_case (case_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE calls (
  id          BIGINT AUTO_INCREMENT PRIMARY KEY,
  case_id     BIGINT NOT NULL,
  task_id     BIGINT NOT NULL,
  seller_id   BIGINT NOT NULL,
  agent_id    BIGINT NOT NULL,
  called_at   DATETIME NOT NULL,
  call_day    DATE NOT NULL,
  result      VARCHAR(16) NOT NULL,       -- success | failed
  fail_reason VARCHAR(32) NOT NULL DEFAULT '',
  tags        VARCHAR(500) NOT NULL DEFAULT '',
  notes       TEXT NOT NULL,
  next_step   VARCHAR(16) NOT NULL DEFAULT '',
  next_date   DATE NULL,
  reasons     VARCHAR(500) NOT NULL DEFAULT '',  -- scenario codes open at call time
  KEY ix_calls_seller (seller_id, called_at),
  KEY ix_calls_day (call_day),
  KEY ix_calls_case (case_id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE capacity_template (
  weekday  TINYINT NOT NULL PRIMARY KEY,   -- 0 = Saturday ... 6 = Friday
  working  TINYINT(1) NOT NULL,
  capacity INT NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE capacity_overrides (
  day        DATE NOT NULL PRIMARY KEY,
  capacity   INT NOT NULL,                -- 0 = holiday / closed
  note       VARCHAR(255) NOT NULL DEFAULT '',
  updated_by BIGINT NULL,
  updated_at DATETIME NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE fail_reasons (
  code           VARCHAR(32)  NOT NULL PRIMARY KEY,
  label          VARCHAR(128) NOT NULL,
  close_case     TINYINT(1) NOT NULL DEFAULT 0,
  retry_days     INT NOT NULL DEFAULT 1,
  counts_attempt TINYINT(1) NOT NULL DEFAULT 1,
  active         TINYINT(1) NOT NULL DEFAULT 1,
  sort           INT NOT NULL DEFAULT 100
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE outcome_tags (
  code   VARCHAR(32)  NOT NULL PRIMARY KEY,
  label  VARCHAR(128) NOT NULL,
  active TINYINT(1) NOT NULL DEFAULT 1,
  sort   INT NOT NULL DEFAULT 100
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE audit_log (
  id         BIGINT AUTO_INCREMENT PRIMARY KEY,
  user_id    BIGINT NULL,
  action     VARCHAR(64) NOT NULL,
  entity     VARCHAR(32) NOT NULL,
  entity_id  VARCHAR(64) NOT NULL,
  detail     TEXT NOT NULL,
  created_at DATETIME NOT NULL,
  KEY ix_audit_created (created_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;
