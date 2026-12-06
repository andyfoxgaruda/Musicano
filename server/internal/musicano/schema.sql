CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE users (
 id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT NOT NULL COLLATE NOCASE UNIQUE,
 password TEXT NOT NULL, role TEXT NOT NULL CHECK(role IN ('admin','user'))
);
CREATE TABLE sessions (
 id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 access_hash BLOB NOT NULL UNIQUE, refresh_hash BLOB NOT NULL UNIQUE,
 access_until INTEGER NOT NULL, refresh_until INTEGER NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX sessions_user ON sessions(user_id);
CREATE TABLE libraries (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE, root TEXT NOT NULL UNIQUE);
CREATE TABLE library_permissions (
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 library_id INTEGER NOT NULL REFERENCES libraries ON DELETE CASCADE,
 can_write INTEGER NOT NULL CHECK(can_write IN (0,1)),
 PRIMARY KEY(user_id,library_id)
);
CREATE TABLE tracks (
 id INTEGER PRIMARY KEY, library_id INTEGER NOT NULL REFERENCES libraries,
 path TEXT NOT NULL, title TEXT NOT NULL, artist TEXT NOT NULL, album TEXT NOT NULL,
 album_artist TEXT NOT NULL, genre TEXT NOT NULL, format TEXT NOT NULL,
 track_no INTEGER NOT NULL, disc INTEGER NOT NULL, year INTEGER NOT NULL,
 size INTEGER NOT NULL, mtime INTEGER NOT NULL, digest TEXT NOT NULL, file_digest TEXT NOT NULL,
 available INTEGER NOT NULL DEFAULT 1, seen TEXT NOT NULL, created_at INTEGER NOT NULL,
 duration_ms INTEGER NOT NULL, sample_rate INTEGER NOT NULL, bit_depth INTEGER NOT NULL,
 bitrate INTEGER NOT NULL, artwork INTEGER NOT NULL, lyrics TEXT NOT NULL,
 UNIQUE(library_id,path)
);
CREATE INDEX tracks_content ON tracks(file_digest,available);
CREATE INDEX tracks_catalogue ON tracks(available,library_id,title COLLATE NOCASE,id);
CREATE INDEX tracks_editions ON tracks(available,album,album_artist);
CREATE TABLE playlists (
 id INTEGER PRIMARY KEY, user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE,
 name TEXT NOT NULL, version INTEGER NOT NULL DEFAULT 1, created_at INTEGER NOT NULL
);
CREATE TABLE playlist_items (
 id INTEGER PRIMARY KEY, playlist_id INTEGER NOT NULL REFERENCES playlists ON DELETE CASCADE,
 track_id INTEGER NOT NULL REFERENCES tracks, position INTEGER NOT NULL
);
CREATE INDEX playlist_positions ON playlist_items(playlist_id,position);
CREATE TABLE queues (
 user_id INTEGER PRIMARY KEY REFERENCES users ON DELETE CASCADE, track_ids TEXT NOT NULL,
 current_index INTEGER NOT NULL, position_ms INTEGER NOT NULL, version INTEGER NOT NULL
);
CREATE TABLE trash (
 id TEXT PRIMARY KEY, track_id INTEGER NOT NULL REFERENCES tracks,
 library_id INTEGER NOT NULL REFERENCES libraries, path TEXT NOT NULL,
 stored_path TEXT NOT NULL, created_at INTEGER NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('pending','ready','restoring'))
);
CREATE TABLE audit_events (
 id INTEGER PRIMARY KEY, user_id INTEGER REFERENCES users ON DELETE SET NULL,
 action TEXT NOT NULL, subject TEXT NOT NULL, created_at INTEGER NOT NULL
);
CREATE INDEX audit_recent ON audit_events(created_at DESC);
