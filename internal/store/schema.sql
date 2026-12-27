CREATE TABLE IF NOT EXISTS media (
  id          INTEGER PRIMARY KEY,
  kind        TEXT    NOT NULL CHECK (kind IN ('movie','episode','track')),
  title       TEXT    NOT NULL,
  year        INTEGER,
  show_title  TEXT,
  album       TEXT,
  season      INTEGER,
  episode     INTEGER,
  duration_s  INTEGER,
  imdb        TEXT,
  tmdb        INTEGER,
  tvdb        INTEGER,
  trakt       INTEGER,
  mbid        TEXT,
  show_imdb   TEXT,
  show_tmdb   INTEGER,
  show_tvdb   INTEGER,
  show_trakt  INTEGER,
  plex_guid   TEXT,
  plex_key    TEXT,
  updated_at  INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS media_plex_guid ON media(plex_guid) WHERE plex_guid IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_imdb  ON media(kind, imdb)  WHERE imdb  IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_tmdb  ON media(kind, tmdb)  WHERE tmdb  IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_tvdb  ON media(kind, tvdb)  WHERE tvdb  IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_trakt ON media(kind, trakt) WHERE trakt IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_show_tvdb  ON media(show_tvdb, season, episode)  WHERE show_tvdb  IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_show_tmdb  ON media(show_tmdb, season, episode)  WHERE show_tmdb  IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_show_imdb  ON media(show_imdb, season, episode)  WHERE show_imdb  IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_show_trakt ON media(show_trakt, season, episode) WHERE show_trakt IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_show_title ON media(show_title, season, episode) WHERE show_title IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_title ON media(kind, title, year);
CREATE INDEX IF NOT EXISTS media_mbid  ON media(mbid) WHERE mbid IS NOT NULL;
CREATE INDEX IF NOT EXISTS media_track ON media(show_title, album, title) WHERE kind = 'track';
-- Search finds shows and episodes by name in this alone, without opening every
-- episode. It takes the place of media_shows, which had only the shows' names.
DROP INDEX IF EXISTS media_shows;
CREATE INDEX IF NOT EXISTS media_episodes ON media(show_title, season, episode, title) WHERE kind = 'episode';

CREATE TABLE IF NOT EXISTS plays (
  id          INTEGER PRIMARY KEY,
  media_id    INTEGER NOT NULL REFERENCES media(id),
  user        TEXT    NOT NULL DEFAULT '',
  watched_at  INTEGER NOT NULL,
  source      TEXT    NOT NULL,
  player      TEXT,
  product     TEXT,    -- the player app, e.g. Plezy (live Plex sessions only)
  private     INTEGER NOT NULL DEFAULT 0, -- from a private (e.g. adult) library: kept locally, never sent out
  UNIQUE (media_id, user, watched_at)
);
CREATE INDEX IF NOT EXISTS plays_watched      ON plays(watched_at);
CREATE INDEX IF NOT EXISTS plays_user_watched ON plays(user, watched_at);
CREATE INDEX IF NOT EXISTS plays_source       ON plays(source); -- plays per source, without reading every play
CREATE INDEX IF NOT EXISTS plays_user_media   ON plays(user, media_id); -- one person's titles, for watched sets and stats

CREATE TABLE IF NOT EXISTS ratings (
  media_id  INTEGER NOT NULL REFERENCES media(id),
  user      TEXT    NOT NULL,
  rating    REAL    NOT NULL,
  rated_at  INTEGER NOT NULL,
  source    TEXT, -- where it came from: plex-sync, plex-webhook, trakt-import...
  PRIMARY KEY (media_id, user)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS sessions (
  key         TEXT PRIMARY KEY,
  media_id    INTEGER NOT NULL,
  user        TEXT    NOT NULL,
  state       TEXT    NOT NULL,
  progress    REAL    NOT NULL DEFAULT 0,
  scrobbled   INTEGER NOT NULL DEFAULT 0,
  updated_at  INTEGER NOT NULL,
  player      TEXT,
  source      TEXT,
  product     TEXT
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS outbox (
  id          INTEGER PRIMARY KEY,
  sink        TEXT    NOT NULL,
  action      TEXT    NOT NULL,
  payload     TEXT    NOT NULL,
  status      TEXT    NOT NULL DEFAULT 'pending',
  attempts    INTEGER NOT NULL DEFAULT 0,
  next_at     INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER NOT NULL,
  done_at     INTEGER,
  last_error  TEXT
);
CREATE INDEX IF NOT EXISTS outbox_pending ON outbox(sink, id) WHERE done_at IS NULL;
CREATE INDEX IF NOT EXISTS outbox_done    ON outbox(done_at)  WHERE done_at IS NOT NULL;
-- The Sync page's totals per service, without reading every queued payload.
CREATE INDEX IF NOT EXISTS outbox_totals  ON outbox(sink, status, done_at);

CREATE TABLE IF NOT EXISTS tokens (
  sink        TEXT PRIMARY KEY,
  access      TEXT NOT NULL,
  refresh     TEXT,
  expires_at  INTEGER
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS kv (
  k TEXT PRIMARY KEY,
  v TEXT NOT NULL
) WITHOUT ROWID;

-- ---------- Plex archive (read-only copy of the server's library) ----------
-- Every item Plex knows about, with the custom fields people edit by hand
-- (sort title, original title, edition, labels, collections, locks).
-- data holds the full metadata JSON, zlib-compressed.
CREATE TABLE IF NOT EXISTS plex_items (
  id             INTEGER PRIMARY KEY,
  server_id      TEXT    NOT NULL,
  rating_key     TEXT    NOT NULL,
  section_id     TEXT,
  section_title  TEXT,
  type           TEXT    NOT NULL,
  guid           TEXT,
  title          TEXT,
  title_sort     TEXT,
  original_title TEXT,
  edition        TEXT,
  year           INTEGER,
  parent_key     TEXT,
  parent_title   TEXT,
  grandparent_key   TEXT,
  grandparent_title TEXT,
  idx            INTEGER,
  parent_idx     INTEGER,
  user_rating    REAL,
  labels         TEXT,
  collections    TEXT,
  locked         TEXT,
  file           TEXT,
  media_id       INTEGER,
  added_at       INTEGER,
  plex_updated_at INTEGER,
  sig            TEXT,
  hash           TEXT,
  data           BLOB,
  seen_at        INTEGER NOT NULL,
  deleted_at     INTEGER,
  UNIQUE (server_id, rating_key)
);
CREATE INDEX IF NOT EXISTS plex_items_guid    ON plex_items(guid) WHERE guid IS NOT NULL;
CREATE INDEX IF NOT EXISTS plex_items_file    ON plex_items(file) WHERE file IS NOT NULL;
-- With deleted_at, so counting a library's items never opens the items: each
-- carries its whole Plex record, and deleted_at sits after it.
DROP INDEX IF EXISTS plex_items_section;
CREATE INDEX IF NOT EXISTS plex_items_sect ON plex_items(server_id, section_id, type, deleted_at);
-- Only DVR recordings (.ts episodes): which shows have one, without reading
-- every episode (PlexShowNamesIn). Must match that query's terms exactly.
CREATE INDEX IF NOT EXISTS plex_items_ts ON plex_items(server_id, section_id, grandparent_title)
  WHERE type='episode' AND deleted_at IS NULL AND lower(file) LIKE '%.ts';
CREATE INDEX IF NOT EXISTS plex_items_title   ON plex_items(title);
CREATE INDEX IF NOT EXISTS plex_items_show    ON plex_items(grandparent_title, parent_idx, idx) WHERE type = 'episode';

-- A long show's episodes in one piece (show_lists.go), worked out from
-- plex_items. The triggers drop a list when any of its episodes changes; rev
-- keeps one that was being made meanwhile from being saved. END stays on the
-- line before it: this file is cut into statements at each semicolon that ends a line.
CREATE TABLE IF NOT EXISTS plex_show_lists (
  show TEXT PRIMARY KEY,
  rev  INTEGER NOT NULL DEFAULT 0,
  list BLOB
) WITHOUT ROWID;
CREATE TRIGGER IF NOT EXISTS plex_show_lists_ins AFTER INSERT ON plex_items WHEN NEW.type='episode' BEGIN
  UPDATE plex_show_lists SET rev=rev+1, list=NULL WHERE show=NEW.grandparent_title; END;
CREATE TRIGGER IF NOT EXISTS plex_show_lists_del AFTER DELETE ON plex_items WHEN OLD.type='episode' BEGIN
  UPDATE plex_show_lists SET rev=rev+1, list=NULL WHERE show=OLD.grandparent_title; END;
CREATE TRIGGER IF NOT EXISTS plex_show_lists_upd AFTER UPDATE OF server_id, rating_key, section_title, type, title, year,
  parent_key, grandparent_title, idx, parent_idx, data, deleted_at ON plex_items WHEN OLD.type='episode' OR NEW.type='episode' BEGIN
  UPDATE plex_show_lists SET rev=rev+1, list=NULL WHERE show IN (OLD.grandparent_title, NEW.grandparent_title); END;

-- Playlists (per user) and collections (per library).
CREATE TABLE IF NOT EXISTS plex_lists (
  id           INTEGER PRIMARY KEY,
  server_id    TEXT    NOT NULL,
  kind         TEXT    NOT NULL CHECK (kind IN ('playlist','collection')),
  owner        TEXT    NOT NULL DEFAULT '',
  rating_key   TEXT    NOT NULL,
  section_id   TEXT,
  title        TEXT    NOT NULL,
  list_type    TEXT,
  smart        INTEGER NOT NULL DEFAULT 0,
  content      TEXT,
  summary      TEXT,
  item_count   INTEGER NOT NULL DEFAULT 0,
  hash         TEXT,
  data         BLOB,
  seen_at      INTEGER NOT NULL,
  deleted_at   INTEGER,
  UNIQUE (server_id, kind, owner, rating_key)
);
CREATE TABLE IF NOT EXISTS plex_list_items (
  list_id     INTEGER NOT NULL REFERENCES plex_lists(id) ON DELETE CASCADE,
  position    INTEGER NOT NULL,
  rating_key  TEXT,
  guid        TEXT,
  type        TEXT,
  title       TEXT,
  file        TEXT,
  PRIMARY KEY (list_id, position)
) WITHOUT ROWID;

-- Every earlier version of an item or list, so a bad edit or a metadata
-- refresh never loses what was there before.
CREATE TABLE IF NOT EXISTS plex_versions (
  id          INTEGER PRIMARY KEY,
  kind        TEXT    NOT NULL,
  ref_id      INTEGER NOT NULL,
  captured_at INTEGER NOT NULL,
  hash        TEXT    NOT NULL,
  data        BLOB    NOT NULL
);
CREATE INDEX IF NOT EXISTS plex_versions_ref ON plex_versions(kind, ref_id, captured_at);

-- ---------- comics (CLZ Comics exports) ----------
CREATE TABLE IF NOT EXISTS comics (
  id           INTEGER PRIMARY KEY,
  ext_key      TEXT    NOT NULL UNIQUE,
  series       TEXT,
  issue        TEXT,
  variant      TEXT,
  title        TEXT,
  publisher    TEXT,
  release_date TEXT,
  cover_date   TEXT,
  barcode      TEXT,
  format       TEXT,
  is_read      INTEGER NOT NULL DEFAULT 0,
  rating       REAL,
  raw          TEXT    NOT NULL,
  imported_at  INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS comics_series ON comics(series, issue);
-- The Comics page lists by series ignoring case, and totals by publisher and
-- read state. Without these it reads every comic's full record each time.
DROP INDEX IF EXISTS comics_series_nc;
-- Everything the list sorts and filters by, and the totals count, in one
-- index: each comic's row also holds its whole imported record.
DROP INDEX IF EXISTS comics_list;
CREATE INDEX IF NOT EXISTS comics_order ON comics(series COLLATE NOCASE, CAST(issue AS REAL), issue, variant, is_read, title, publisher, barcode); -- in the list's own order, so nothing is sorted
CREATE INDEX IF NOT EXISTS comics_publisher ON comics(publisher);
CREATE INDEX IF NOT EXISTS comics_read      ON comics(is_read);
CREATE TABLE IF NOT EXISTS comic_reads (
  comic_id  INTEGER NOT NULL REFERENCES comics(id) ON DELETE CASCADE,
  read_at   INTEGER NOT NULL,
  source    TEXT    NOT NULL,
  PRIMARY KEY (comic_id, read_at)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS comic_reads_at ON comic_reads(read_at);

-- ---------- Sonarr / Radarr / Whisparr library snapshots ----------
CREATE TABLE IF NOT EXISTS arr_items (
  instance    TEXT    NOT NULL,
  arr_id      INTEGER NOT NULL,
  kind        TEXT    NOT NULL,
  title       TEXT,
  year        INTEGER,
  tvdb        INTEGER,
  tmdb        INTEGER,
  imdb        TEXT,
  monitored   INTEGER,
  path        TEXT,
  hash        TEXT,
  data        BLOB,
  seen_at     INTEGER NOT NULL,
  deleted_at  INTEGER,
  PRIMARY KEY (instance, arr_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS arr_items_tmdb ON arr_items(tmdb) WHERE tmdb IS NOT NULL;
CREATE INDEX IF NOT EXISTS arr_items_tvdb ON arr_items(tvdb) WHERE tvdb IS NOT NULL;
CREATE INDEX IF NOT EXISTS arr_items_imdb ON arr_items(imdb) WHERE imdb IS NOT NULL;
-- Everything the catalog lists, so it never opens a row: each row carries the
-- whole Sonarr or Radarr record, and deleted_at sits after it.
DROP INDEX IF EXISTS arr_items_title;
CREATE INDEX IF NOT EXISTS arr_items_list ON arr_items(title COLLATE NOCASE, instance, kind, year, tvdb, tmdb, imdb, deleted_at) WHERE deleted_at IS NULL;
CREATE TABLE IF NOT EXISTS arr_config (
  instance    TEXT    NOT NULL,
  name        TEXT    NOT NULL,
  hash        TEXT    NOT NULL,
  data        BLOB    NOT NULL,
  captured_at INTEGER NOT NULL,
  PRIMARY KEY (instance, name, captured_at)
) WITHOUT ROWID;

-- ---------- AI recommendations ----------
CREATE TABLE IF NOT EXISTS rec_runs (
  id          INTEGER PRIMARY KEY,
  created_at  INTEGER NOT NULL,
  user        TEXT    NOT NULL,
  provider    TEXT    NOT NULL,
  model       TEXT    NOT NULL,
  prompt      TEXT    NOT NULL,
  response    TEXT,
  error       TEXT,
  error_detail TEXT
);
CREATE TABLE IF NOT EXISTS rec_ignores (
  user        TEXT    NOT NULL,
  kind        TEXT    NOT NULL,
  norm        TEXT    NOT NULL,
  title       TEXT    NOT NULL,
  year        INTEGER,
  created_at  INTEGER NOT NULL,
  reason      TEXT,
  PRIMARY KEY (user, kind, norm)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS recs (
  id          INTEGER PRIMARY KEY,
  run_id      INTEGER NOT NULL REFERENCES rec_runs(id) ON DELETE CASCADE,
  kind        TEXT    NOT NULL,
  title       TEXT    NOT NULL,
  year        INTEGER,
  reason      TEXT,
  imdb        TEXT,
  tmdb        INTEGER,
  tvdb        INTEGER,
  in_plex     INTEGER NOT NULL DEFAULT 0,
  seen        INTEGER NOT NULL DEFAULT 0,
  added_to    TEXT,
  providers   TEXT,
  overview    TEXT,
  because     TEXT,
  tmdb_rating REAL,
  tmdb_votes  INTEGER,
  imdb_rating REAL,
  imdb_votes  INTEGER,
  rt          TEXT,
  detail_at   INTEGER
);
CREATE INDEX IF NOT EXISTS recs_run ON recs(run_id);
CREATE INDEX IF NOT EXISTS recs_kind_title ON recs(kind, title)
;

-- ---------- books, audiobooks and games ----------
-- One row per title per source. raw is the source's JSON or CSV row,
-- zlib-compressed. norm_key lets stats merge the same title across sources,
-- but the rows themselves are never merged.
CREATE TABLE IF NOT EXISTS shelf_items (
  id            INTEGER PRIMARY KEY,
  media_type    TEXT    NOT NULL CHECK (media_type IN ('book','audiobook','game')),
  source        TEXT    NOT NULL,
  ext_key       TEXT    NOT NULL,
  title         TEXT    NOT NULL,
  norm_key      TEXT    NOT NULL,
  creator       TEXT,
  series        TEXT,
  platform      TEXT,
  isbn          TEXT,
  asin          TEXT,
  year          INTEGER,
  pages         INTEGER,
  duration_s    INTEGER,
  status        TEXT,
  rating        REAL,
  progress      REAL,
  playtime_s    INTEGER,
  last_activity INTEGER,
  raw           BLOB,
  first_seen    INTEGER NOT NULL,
  updated_at    INTEGER NOT NULL,
  UNIQUE (source, ext_key)
);
CREATE INDEX IF NOT EXISTS shelf_items_recent ON shelf_items(media_type, COALESCE(last_activity,0) DESC, title COLLATE NOCASE, id);
CREATE INDEX IF NOT EXISTS shelf_items_norm   ON shelf_items(media_type, norm_key);
CREATE INDEX IF NOT EXISTS shelf_items_status ON shelf_items(media_type, status); -- the status filter's choices, without reading every item

-- Every read, listen or play is its own row. kind: session (time spent),
-- finish (a completed read or game), play (activity without a duration),
-- baseline (lifetime playtime when a game was first seen). at = 0 means the
-- source counted a read but gave no date.
CREATE TABLE IF NOT EXISTS shelf_events (
  id          INTEGER PRIMARY KEY,
  item_id     INTEGER NOT NULL REFERENCES shelf_items(id) ON DELETE CASCADE,
  user        TEXT    NOT NULL DEFAULT '',
  kind        TEXT    NOT NULL CHECK (kind IN ('session','finish','play','baseline')),
  ext_id      TEXT    NOT NULL,
  at          INTEGER NOT NULL,
  started_at  INTEGER,
  duration_s  INTEGER,
  progress    REAL,
  device      TEXT,
  source      TEXT    NOT NULL,
  raw         BLOB,
  UNIQUE (item_id, ext_id)
);
DROP INDEX IF EXISTS shelf_events_at;
CREATE INDEX IF NOT EXISTS shelf_events_recent ON shelf_events(at, item_id, kind); -- the latest of one kind of item, without opening the others
CREATE INDEX IF NOT EXISTS shelf_events_kind ON shelf_events(kind, at);
CREATE INDEX IF NOT EXISTS shelf_events_item ON shelf_events(item_id, kind);

-- Records from imports with no place in plays or ratings (watchlists, lists,
-- comments, whole-show ratings). raw is zlib-compressed.
CREATE TABLE IF NOT EXISTS import_extras (
  hash        TEXT PRIMARY KEY,
  source      TEXT NOT NULL,
  kind        TEXT NOT NULL,
  title       TEXT,
  raw         BLOB NOT NULL,
  imported_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS import_extras_kind ON import_extras(source, kind);

-- ---------- auto-delete ----------
-- Who must watch a title before its files may be removed. Off unless enabled.
CREATE TABLE IF NOT EXISTS autodelete_rules (
  instance   TEXT    NOT NULL,
  arr_id     INTEGER NOT NULL,
  users      TEXT    NOT NULL DEFAULT '[]',
  enabled    INTEGER NOT NULL DEFAULT 0,
  grace_days INTEGER NOT NULL DEFAULT 1,  -- before version 13; no longer read
  grace_hours INTEGER NOT NULL DEFAULT 24, -- before version 15; no longer read
  grace_minutes INTEGER NOT NULL DEFAULT 60, -- this title's own wait after the last watch
  whole_series INTEGER NOT NULL DEFAULT 0, -- remove the whole show once every episode is watched
  keep_last INTEGER NOT NULL DEFAULT 0, -- the show's newest episodes that always stay
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (instance, arr_id)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS autodelete_log (
  id       INTEGER PRIMARY KEY,
  at       INTEGER NOT NULL,
  instance TEXT    NOT NULL,
  title    TEXT    NOT NULL,
  item     TEXT    NOT NULL,
  users    TEXT    NOT NULL,
  status   TEXT    NOT NULL
);
-- A file that has met its rule waits here before it is deleted, so a mistake
-- can be cancelled. state: pending, or kept (never delete this file).
CREATE TABLE IF NOT EXISTS autodelete_pending (
  key      TEXT PRIMARY KEY,
  source   TEXT    NOT NULL,
  title    TEXT    NOT NULL,
  item     TEXT    NOT NULL,
  detail   TEXT,
  ready_at INTEGER NOT NULL,
  due_at   INTEGER NOT NULL,
  state    TEXT    NOT NULL DEFAULT 'pending'
) WITHOUT ROWID;

-- ---------- settings saved from the web UI ----------
-- Override environment variables. An empty value means "use the default".
CREATE TABLE IF NOT EXISTS settings (
  k          TEXT PRIMARY KEY,
  v          TEXT NOT NULL,
  updated_at INTEGER NOT NULL
) WITHOUT ROWID;

-- ---------- sign-in (sessions, MFA, passkeys, API tokens) ----------
-- Secrets that grant access (session ids, recovery codes, API tokens) are
-- stored only as SHA-256 hashes.
CREATE TABLE IF NOT EXISTS auth_sessions (
  id_hash    TEXT PRIMARY KEY,
  user       TEXT    NOT NULL,
  mfa_done   INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  seen_at    INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  ip         TEXT,
  agent      TEXT
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS auth_totp (
  user       TEXT PRIMARY KEY,
  secret     TEXT    NOT NULL,
  enabled    INTEGER NOT NULL DEFAULT 0,
  last_step  INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS auth_recovery (
  user      TEXT NOT NULL,
  code_hash TEXT NOT NULL,
  used_at   INTEGER,
  PRIMARY KEY (user, code_hash)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS auth_passkeys (
  id         TEXT PRIMARY KEY,
  user       TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  rp_id      TEXT    NOT NULL,
  credential TEXT    NOT NULL,
  created_at INTEGER NOT NULL,
  last_used  INTEGER
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS auth_tokens (
  hash       TEXT PRIMARY KEY,
  user       TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  created_at INTEGER NOT NULL,
  last_used  INTEGER
) WITHOUT ROWID;
-- ---------- people, roles and requests ----------
-- The owner (ADMIN_USER) is not stored here: it always has every permission.
-- grants and denies are JSON lists of permission names that override the role.
CREATE TABLE IF NOT EXISTS accounts (
  name       TEXT PRIMARY KEY,
  display    TEXT    NOT NULL DEFAULT '',
  password   TEXT    NOT NULL DEFAULT '',
  role       TEXT    NOT NULL DEFAULT 'member',
  plex_user  TEXT    NOT NULL DEFAULT '',
  grants     TEXT    NOT NULL DEFAULT '[]',
  denies     TEXT    NOT NULL DEFAULT '[]',
  disabled   INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS roles (
  id         TEXT PRIMARY KEY,
  name       TEXT    NOT NULL,
  perms      TEXT    NOT NULL DEFAULT '[]',
  created_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS invites (
  code_hash  TEXT PRIMARY KEY,
  role       TEXT    NOT NULL,
  plex_user  TEXT    NOT NULL DEFAULT '',
  note       TEXT    NOT NULL DEFAULT '',
  reset_for  TEXT    NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL,
  used_by    TEXT    NOT NULL DEFAULT '',
  used_at    INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS requests (
  id         INTEGER PRIMARY KEY,
  user       TEXT    NOT NULL,
  kind       TEXT    NOT NULL,
  title      TEXT    NOT NULL,
  detail     TEXT    NOT NULL DEFAULT '',
  perm       TEXT    NOT NULL DEFAULT '',
  status     TEXT    NOT NULL DEFAULT 'waiting',
  answer     TEXT    NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  decided_at INTEGER NOT NULL DEFAULT 0,
  decided_by TEXT    NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS requests_status ON requests(status, created_at);
CREATE TABLE IF NOT EXISTS jobs (
  id         TEXT PRIMARY KEY,
  kind       TEXT    NOT NULL,
  name       TEXT    NOT NULL,
  state      TEXT    NOT NULL,
  message    TEXT    NOT NULL DEFAULT '',
  err        TEXT    NOT NULL DEFAULT '',
  params     TEXT    NOT NULL DEFAULT '',
  checkpoint TEXT    NOT NULL DEFAULT '',
  created    INTEGER NOT NULL,
  updated    INTEGER NOT NULL,
  done       INTEGER NOT NULL DEFAULT 0,
  total      INTEGER NOT NULL DEFAULT 0
) WITHOUT ROWID;

-- Plays someone removed from their history. Imports and scans don't add a
-- play back when it matches one of these; marking it watched again does.
CREATE TABLE IF NOT EXISTS removed_plays (
  media_id   INTEGER NOT NULL,
  user       TEXT    NOT NULL DEFAULT '',
  watched_at INTEGER NOT NULL,
  removed_at INTEGER NOT NULL,
  PRIMARY KEY (media_id, user, watched_at)
);

-- ---------- watching: watchlist, lists, check-ins ----------
-- Titles someone wants to watch. list_id 0 is the watchlist; any other value
-- is one of watch_lists. Removed rows keep removed_at, so a later import
-- doesn't put back what someone took off. ext_hash names the imported record
-- (import_extras) a row came from.
CREATE TABLE IF NOT EXISTS watch_lists (
  id          INTEGER PRIMARY KEY,
  name        TEXT    NOT NULL,
  source      TEXT    NOT NULL DEFAULT 'web',
  created_at  INTEGER NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS watch_lists_name ON watch_lists(name COLLATE NOCASE);
CREATE TABLE IF NOT EXISTS watch_items (
  id          INTEGER PRIMARY KEY,
  list_id     INTEGER NOT NULL DEFAULT 0,
  kind        TEXT    NOT NULL CHECK (kind IN ('movie','show')),
  title       TEXT    NOT NULL,
  norm        TEXT    NOT NULL,
  year        INTEGER NOT NULL DEFAULT 0,
  imdb        TEXT,
  tmdb        INTEGER,
  tvdb        INTEGER,
  source      TEXT    NOT NULL DEFAULT 'web',
  ext_hash    TEXT,
  added_at    INTEGER NOT NULL,
  removed_at  INTEGER,
  UNIQUE (list_id, kind, norm, year)
);
CREATE INDEX IF NOT EXISTS watch_items_list ON watch_items(list_id, removed_at, added_at);
CREATE UNIQUE INDEX IF NOT EXISTS watch_items_ext ON watch_items(ext_hash) WHERE ext_hash IS NOT NULL;

-- "I'm watching this now": open until finished, cancelled, or its running
-- time has passed, when it is recorded as a play.
CREATE TABLE IF NOT EXISTS checkins (
  id          INTEGER PRIMARY KEY,
  media_id    INTEGER NOT NULL,
  user        TEXT    NOT NULL DEFAULT '',
  started_at  INTEGER NOT NULL,
  ends_at     INTEGER NOT NULL,
  state       TEXT    NOT NULL DEFAULT 'watching' CHECK (state IN ('watching','done','cancelled'))
);
CREATE INDEX IF NOT EXISTS checkins_open ON checkins(state, ends_at);

-- Shows a person has dropped: no more reminders (Continue watching, coming
-- soon, the calendar's "yours", episode notices). Plays still count, and
-- watching it again doesn't undrop it; only Undrop does.
CREATE TABLE IF NOT EXISTS dropped_shows (
  user        TEXT    NOT NULL,
  title_key   TEXT    NOT NULL, -- lower-case title, as shows are matched elsewhere
  title       TEXT    NOT NULL,
  dropped_at  INTEGER NOT NULL,
  PRIMARY KEY (user, title_key)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS offline_devices (
  id         TEXT PRIMARY KEY,
  plex       TEXT    NOT NULL,
  name       TEXT    NOT NULL DEFAULT '',
  app        TEXT    NOT NULL DEFAULT '',
  last_seen  INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS offline_files (
  id          INTEGER PRIMARY KEY,
  device      TEXT    NOT NULL,
  plex        TEXT    NOT NULL,
  item_key    TEXT    NOT NULL,
  title       TEXT    NOT NULL DEFAULT '',
  section     TEXT    NOT NULL DEFAULT '',
  size        INTEGER NOT NULL DEFAULT 0,
  converted   INTEGER NOT NULL DEFAULT 0,
  status      TEXT    NOT NULL DEFAULT 'downloading',
  started     INTEGER NOT NULL DEFAULT 0,
  updated     INTEGER NOT NULL DEFAULT 0,
  remove_at   INTEGER NOT NULL DEFAULT 0,
  remove_by   TEXT    NOT NULL DEFAULT '',
  UNIQUE(device, item_key)
);
CREATE INDEX IF NOT EXISTS offline_files_plex ON offline_files(plex);

-- How each Plex session was sent (as it is, repackaged, converted), noted by
-- Now Playing while it plays. For the reports.
CREATE TABLE IF NOT EXISTS plex_streams (
  key         TEXT PRIMARY KEY,
  user        TEXT NOT NULL DEFAULT '',
  guid        TEXT,
  kind        TEXT NOT NULL DEFAULT '',
  title       TEXT NOT NULL DEFAULT '',
  show_title  TEXT,
  section_id  TEXT,
  player      TEXT,
  product     TEXT,
  mode        TEXT NOT NULL,
  first_at    INTEGER NOT NULL,
  last_at     INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS plex_streams_first ON plex_streams(first_at);
-- What the reports read of each title, so they never open the items: each
-- carries its whole Plex record.
CREATE INDEX IF NOT EXISTS plex_items_report ON plex_items(type, added_at, section_id, guid, title, year, grandparent_title, deleted_at) WHERE deleted_at IS NULL;
-- The libraries and their names, without opening the items: listing them read
-- every item's whole Plex record, 20 seconds on a large library.
CREATE INDEX IF NOT EXISTS plex_items_libs ON plex_items(section_id, section_title, deleted_at) WHERE deleted_at IS NULL;
