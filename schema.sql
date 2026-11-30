CREATE TABLE players (
  id INTEGER PRIMARY KEY, world_id TEXT UNIQUE, name TEXT NOT NULL,
  name_key TEXT NOT NULL UNIQUE, telegram_handle TEXT NOT NULL DEFAULT '',
  telegram_chat_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'Active',
  elo INTEGER NOT NULL DEFAULT 1000, matches_played INTEGER NOT NULL DEFAULT 0,
  tournaments_won INTEGER NOT NULL DEFAULT 0, pc_1v1 INTEGER NOT NULL DEFAULT 0,
  pc_2v2 INTEGER NOT NULL DEFAULT 0, pc_3v3 INTEGER NOT NULL DEFAULT 0,
  pc_4v4 INTEGER NOT NULL DEFAULT 0, console_1v1 INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE accounts (
  id INTEGER PRIMARY KEY, username TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password_hash TEXT NOT NULL, role TEXT NOT NULL CHECK (role IN ('admin','player')),
  player_id INTEGER UNIQUE REFERENCES players(id), must_change INTEGER NOT NULL DEFAULT 0,
  CHECK ((role='admin' AND player_id IS NULL) OR (role='player' AND player_id IS NOT NULL))
);
CREATE TABLE sessions (
  token_hash TEXT PRIMARY KEY, account_id INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
  expires_at INTEGER NOT NULL
);
CREATE INDEX sessions_expiration ON sessions(expires_at);
CREATE TABLE login_limits (
  lookup TEXT PRIMARY KEY, attempts INTEGER NOT NULL, expires_at INTEGER NOT NULL
);
CREATE TABLE tournaments (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL,
  starts TEXT NOT NULL DEFAULT '', ends TEXT NOT NULL DEFAULT '', winner TEXT NOT NULL DEFAULT '',
  runner_up TEXT NOT NULL DEFAULT '', notes TEXT NOT NULL DEFAULT '', metadata TEXT NOT NULL DEFAULT '{}'
);
CREATE TABLE matches (
  id TEXT PRIMARY KEY, tournament_id TEXT REFERENCES tournaments(id),
  stage TEXT NOT NULL, round_no INTEGER NOT NULL DEFAULT 0, format TEXT NOT NULL,
  player1 TEXT NOT NULL DEFAULT '', player2 TEXT NOT NULL DEFAULT '',
  player1_id INTEGER REFERENCES players(id), player2_id INTEGER REFERENCES players(id),
  score1 INTEGER NOT NULL DEFAULT 0, score2 INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'pending', winner TEXT NOT NULL DEFAULT '', settled_at TEXT NOT NULL DEFAULT '',
  shift1 INTEGER NOT NULL DEFAULT 0, shift2 INTEGER NOT NULL DEFAULT 0,
  civ1 TEXT NOT NULL DEFAULT '', civ2 TEXT NOT NULL DEFAULT '', map_name TEXT NOT NULL DEFAULT '',
  reported_by INTEGER REFERENCES players(id), proposal TEXT NOT NULL DEFAULT '{}',
  next_match TEXT REFERENCES matches(id) DEFERRABLE INITIALLY DEFERRED,
  next_side INTEGER CHECK(next_side IN (1,2)), created_here INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX matches_tournament ON matches(tournament_id, stage, round_no);
CREATE INDEX match_player1 ON matches(player1_id);
CREATE INDEX match_player2 ON matches(player2_id);
CREATE TABLE registrations (
  id INTEGER PRIMARY KEY, player_id INTEGER REFERENCES players(id), player_name TEXT NOT NULL,
  world_id TEXT NOT NULL, telegram TEXT NOT NULL, kind TEXT NOT NULL, created TEXT NOT NULL,
  decision TEXT NOT NULL DEFAULT 'pending', tournament_id TEXT REFERENCES tournaments(id)
);
CREATE UNIQUE INDEX one_registration_per_event ON registrations(tournament_id, player_id) WHERE tournament_id IS NOT NULL;
CREATE TABLE maps (id TEXT PRIMARY KEY, name TEXT NOT NULL, kind TEXT NOT NULL, status TEXT NOT NULL);
CREATE TABLE civs (
  name TEXT PRIMARY KEY COLLATE NOCASE, cost INTEGER NOT NULL DEFAULT 0,
  tier TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE player_civs (
  player_id INTEGER NOT NULL REFERENCES players(id), civ TEXT NOT NULL,
  games INTEGER NOT NULL, wins INTEGER NOT NULL, raw_rate REAL NOT NULL, bayes_rate REAL NOT NULL,
  modifier REAL NOT NULL, PRIMARY KEY(player_id,civ)
);
CREATE TABLE civ_picks (
  id INTEGER PRIMARY KEY, player_id INTEGER REFERENCES players(id), player_name TEXT NOT NULL,
  seed TEXT NOT NULL, budget INTEGER NOT NULL, spent INTEGER NOT NULL,
  minimum INTEGER NOT NULL, count INTEGER NOT NULL, selection TEXT NOT NULL,
  created TEXT NOT NULL, tournament_id TEXT REFERENCES tournaments(id)
);
CREATE UNIQUE INDEX one_civ_pick_per_event ON civ_picks(tournament_id,player_id) WHERE tournament_id IS NOT NULL;
CREATE TABLE prediction_polls (
  id TEXT PRIMARY KEY, match_id TEXT REFERENCES matches(id), player1 TEXT NOT NULL,
  player2 TEXT NOT NULL, probability1 REAL NOT NULL, probability2 REAL NOT NULL,
  status TEXT NOT NULL DEFAULT 'open'
);
CREATE TABLE bettors (
  id TEXT PRIMARY KEY, name TEXT NOT NULL, handle TEXT NOT NULL,
  points INTEGER NOT NULL, updated TEXT NOT NULL
);
CREATE TABLE predictions (
  poll_id TEXT NOT NULL REFERENCES prediction_polls(id), bettor_id TEXT NOT NULL REFERENCES bettors(id),
  choice INTEGER NOT NULL, payout INTEGER NOT NULL DEFAULT 0, outcome TEXT NOT NULL, created TEXT NOT NULL,
  PRIMARY KEY(poll_id,bettor_id)
);
CREATE TABLE telegram_updates (id INTEGER PRIMARY KEY, received INTEGER NOT NULL);
CREATE TABLE audit (
  id INTEGER PRIMARY KEY, actor TEXT NOT NULL, action TEXT NOT NULL, target TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '', occurred TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE legacy_sheets (name TEXT PRIMARY KEY, visibility TEXT NOT NULL);
CREATE TABLE legacy_rows (
  sheet TEXT NOT NULL REFERENCES legacy_sheets(name), row_no INTEGER NOT NULL,
  cells TEXT NOT NULL, PRIMARY KEY(sheet,row_no)
);
CREATE TABLE import_runs (
  checksum TEXT PRIMARY KEY, imported TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP,
  report TEXT NOT NULL
);
