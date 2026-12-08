package compat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

func (b Backend) Migrate(ctx context.Context) error {
	tx, err := b.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS compat_schema (version INTEGER PRIMARY KEY);
CREATE TABLE IF NOT EXISTS compat_starred (
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE, entity_id TEXT NOT NULL,
 kind TEXT NOT NULL CHECK(kind IN ('artist','album')), created_at INTEGER NOT NULL,
 PRIMARY KEY(user_id,entity_id)
);
CREATE TABLE IF NOT EXISTS compat_ratings (
 user_id INTEGER NOT NULL REFERENCES users ON DELETE CASCADE, entity_id TEXT NOT NULL,
 rating INTEGER NOT NULL CHECK(rating BETWEEN 1 AND 5), PRIMARY KEY(user_id,entity_id)
);
CREATE TABLE IF NOT EXISTS compat_queue_meta (
 user_id INTEGER PRIMARY KEY REFERENCES users ON DELETE CASCADE,
 changed INTEGER NOT NULL, changed_by TEXT NOT NULL, version INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS compat_playlist_meta (
 playlist_id INTEGER PRIMARY KEY REFERENCES playlists ON DELETE CASCADE,
 changed INTEGER NOT NULL, comment TEXT NOT NULL, public INTEGER NOT NULL CHECK(public IN (0,1))
);
CREATE TRIGGER IF NOT EXISTS compat_queue_created AFTER INSERT ON queues BEGIN
 INSERT INTO compat_queue_meta(user_id,changed,changed_by,version) VALUES(new.user_id,unixepoch(),'Musicano',new.version);
END;
CREATE TRIGGER IF NOT EXISTS compat_queue_updated AFTER UPDATE ON queues BEGIN
 INSERT INTO compat_queue_meta(user_id,changed,changed_by,version) VALUES(new.user_id,unixepoch(),'Musicano',new.version)
 ON CONFLICT(user_id) DO UPDATE SET changed=excluded.changed,changed_by=excluded.changed_by,version=excluded.version;
END;
INSERT OR IGNORE INTO compat_queue_meta(user_id,changed,changed_by,version)
 SELECT user_id,unixepoch(),'Musicano',version FROM queues;
CREATE TRIGGER IF NOT EXISTS compat_playlist_updated AFTER UPDATE ON playlists BEGIN
 INSERT INTO compat_playlist_meta(playlist_id,changed,comment,public) VALUES(new.id,unixepoch(),'',0)
 ON CONFLICT(playlist_id) DO UPDATE SET changed=excluded.changed;
END;
INSERT OR IGNORE INTO compat_schema(version) VALUES(1);`)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func epoch(seconds int64) string { return formatTime(time.Unix(seconds, 0)) }

func (q request) userState(name string) (responseNode, error) {
	if q.backend.DB == nil {
		return responseNode{}, errUnsupported
	}
	switch name {
	case "star", "unstar":
		return responseNode{}, q.star(name == "star")
	case "getStarred", "getStarred2":
		return q.starred(name)
	case "setRating":
		return responseNode{}, q.setRating()
	case "scrobble":
		return responseNode{}, q.scrobble()
	case "getNowPlaying":
		return q.nowPlaying()
	case "getPlayQueue":
		return q.getQueue()
	case "savePlayQueue":
		return responseNode{}, q.saveQueue()
	default:
		return responseNode{}, errUnsupported
	}
}

func (q request) validateEntities(ids []string) error {
	if len(ids) > 500 {
		return errParameter
	}
	var catalog catalogue
	for _, id := range ids {
		kind := entityKind(id)
		if kind == "song" {
			if _, err := q.find(id); err != nil {
				return err
			}
			continue
		}
		if catalog.artists == nil {
			var err error
			catalog, err = q.catalogue("", 0)
			if err != nil {
				return err
			}
		}
		if (kind == "artist" && catalog.artists[id] == nil) || (kind == "album" && catalog.albums[id] == nil) {
			return errNotFound
		}
	}
	return nil
}

func (q request) star(add bool) error {
	var ids []string
	for _, pair := range []struct{ param, kind string }{{"id", ""}, {"artistId", "artist"}, {"albumId", "album"}} {
		for _, id := range q.values[pair.param] {
			if pair.kind != "" && pair.kind != entityKind(id) {
				return errParameter
			}
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > 500 {
		return errParameter
	}
	if add {
		if err := q.validateEntities(ids); err != nil {
			return err
		}
	}
	tx, err := q.backend.DB.BeginTx(q.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for _, id := range ids {
		kind := entityKind(id)
		switch {
		case kind == "song":
			trackID, e := strconv.ParseInt(id, 10, 64)
			if e != nil || trackID < 1 {
				return errParameter
			}
			if add {
				_, err = tx.ExecContext(q.ctx, "INSERT OR IGNORE INTO track_favourites(user_id,track_id,created_at) VALUES(?,?,?)", q.user, trackID, now)
			} else {
				_, err = tx.ExecContext(q.ctx, "DELETE FROM track_favourites WHERE user_id=? AND track_id=?", q.user, trackID)
			}
		case add:
			_, err = tx.ExecContext(q.ctx, "INSERT OR IGNORE INTO compat_starred(user_id,entity_id,kind,created_at) VALUES(?,?,?,?)", q.user, id, kind, now)
		default:
			_, err = tx.ExecContext(q.ctx, "DELETE FROM compat_starred WHERE user_id=? AND entity_id=?", q.user, id)
		}
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (q request) starred(name string) (responseNode, error) {
	folder, err := intParam(q.values, "musicFolderId", 0, 1, 1<<31-1)
	if err != nil {
		return responseNode{}, err
	}
	name = strings.TrimPrefix(name, "get")
	name = strings.ToLower(name)
	body := node(name, nil)
	for _, kind := range []string{"artist", "album", "song"} {
		body.groups[kind] = nil
	}
	rows, err := q.backend.DB.QueryContext(q.ctx, `SELECT entity_id,kind,created_at FROM compat_starred WHERE user_id=?
		UNION ALL SELECT track_id,'song',created_at FROM track_favourites WHERE user_id=?
		ORDER BY created_at DESC,entity_id`, q.user, q.user)
	if err != nil {
		return responseNode{}, err
	}
	type item struct {
		id, kind string
		stamp    int64
	}
	var items []item
	for rows.Next() {
		var a item
		if err := rows.Scan(&a.id, &a.kind, &a.stamp); err != nil {
			_ = rows.Close()
			return responseNode{}, err
		}
		items = append(items, a)
	}
	if err := closeRows(rows); err != nil {
		return responseNode{}, err
	}
	var c catalogue
	for _, a := range items {
		if a.kind != "song" && c.artists == nil {
			c, err = q.catalogue("", int64(folder))
			if err != nil {
				return responseNode{}, err
			}
		}
		var row responseNode
		switch a.kind {
		case "artist":
			if a := c.artists[a.id]; a != nil {
				row = a.wire("artist")
			}
		case "album":
			if a := c.albums[a.id]; a != nil {
				row = a.wire("album", name == "starred")
			}
		case "song":
			t, err := q.find(a.id)
			if errors.Is(err, errNotFound) {
				continue
			}
			if err != nil {
				return responseNode{}, err
			}
			if folder != 0 && t.LibraryID != int64(folder) {
				continue
			}
			row = song(t, "song")
		}
		if row.name != "" {
			row.fields["starred"] = epoch(a.stamp)
			body.groups[a.kind] = append(body.groups[a.kind], row)
		}
	}
	return body, nil
}

func (q request) setRating() error {
	id := q.values.Get("id")
	rating, err := intParam(q.values, "rating", -1, 0, 5)
	if err != nil || id == "" || rating < 0 {
		return errParameter
	}
	if err := q.validateEntities([]string{id}); err != nil {
		return err
	}
	if rating == 0 {
		_, err = q.backend.DB.ExecContext(q.ctx, "DELETE FROM compat_ratings WHERE user_id=? AND entity_id=?", q.user, id)
	} else {
		_, err = q.backend.DB.ExecContext(q.ctx, `INSERT INTO compat_ratings(user_id,entity_id,rating) VALUES(?,?,?)
			ON CONFLICT(user_id,entity_id) DO UPDATE SET rating=excluded.rating`, q.user, id, rating)
	}
	return err
}

func (q request) trackIDs(raw []string, maxCount int) ([]int64, error) {
	if len(raw) > maxCount {
		return nil, errParameter
	}
	ids := make([]int64, 0, len(raw))
	for _, value := range raw {
		t, err := q.find(value)
		if err != nil {
			return nil, err
		}
		ids = append(ids, t.ID)
	}
	return ids, nil
}

func (q request) scrobble() error {
	ids, err := q.trackIDs(q.values["id"], 500)
	if err != nil {
		return err
	}
	timestamps := q.values["time"]
	if len(ids) == 0 || (len(timestamps) != 0 && len(timestamps) != len(ids)) {
		return errParameter
	}
	submission := true
	if raw := q.values.Get("submission"); raw != "" {
		submission, err = strconv.ParseBool(raw)
		if err != nil {
			return errParameter
		}
	}
	tx, err := q.backend.DB.BeginTx(q.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	for i, id := range ids {
		stamp, kind := now, "start"
		var eventID any
		if submission {
			kind = "complete"
		}
		if len(timestamps) != 0 {
			ms, err := strconv.ParseInt(timestamps[i], 10, 64)
			if err != nil || ms <= 0 || ms/1000 > now+300 {
				return errParameter
			}
			stamp = ms / 1000
			eventID = "subsonic:" + kind + ":" + strconv.FormatInt(id, 10) + ":" + strconv.FormatInt(ms, 10)
		}
		if _, err := tx.ExecContext(q.ctx, `INSERT INTO listening_events(user_id,track_id,kind,position_ms,origin,source,created_at,client_id)
			VALUES(?,?,?,0,'manual','local',?,?) ON CONFLICT(user_id,client_id) DO NOTHING`, q.user, id, kind, stamp, eventID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (q request) nowPlaying() (responseNode, error) {
	// Keep listening activity private. The requesting account can see playback
	// reported by its own devices under both interfaces.
	body := node("nowPlaying", nil)
	body.groups["entry"] = nil
	var id, stamp, position int64
	var username, kind string
	err := q.backend.DB.QueryRowContext(q.ctx, `SELECT e.track_id,e.created_at,e.kind,e.position_ms,u.username
		FROM listening_events e JOIN users u ON u.id=e.user_id
		WHERE e.user_id=? AND e.created_at>? AND e.kind IN ('start','progress','complete','skip')
		ORDER BY e.created_at DESC,e.id DESC LIMIT 1`, q.user, time.Now().Add(-10*time.Minute).Unix()).Scan(&id, &stamp, &kind, &position, &username)
	if errors.Is(err, sql.ErrNoRows) {
		return body, nil
	}
	if err != nil {
		return responseNode{}, err
	}
	if kind == "skip" || kind == "complete" {
		return body, nil
	}
	t, err := q.find(strconv.FormatInt(id, 10))
	if errors.Is(err, errNotFound) {
		return body, nil
	}
	if err != nil {
		return responseNode{}, err
	}
	entry := song(t, "entry")
	entry.fields["username"], entry.fields["minutesAgo"], entry.fields["playerId"] = username, max(0, (time.Now().Unix()-stamp)/60), 0
	entry.fields["state"], entry.fields["positionMs"] = "playing", position
	body.groups["entry"] = append(body.groups["entry"], entry)
	return body, nil
}

func (q request) getQueue() (responseNode, error) {
	var raw, username, client string
	var index int
	var position, changed int64
	err := q.backend.DB.QueryRowContext(q.ctx, `SELECT q.track_ids,q.current_index,q.position_ms,u.username,COALESCE(m.changed,0),COALESCE(m.changed_by,'Musicano')
		FROM queues q JOIN users u ON u.id=q.user_id LEFT JOIN compat_queue_meta m ON m.user_id=q.user_id AND m.version=q.version WHERE q.user_id=?`,
		q.user).Scan(&raw, &index, &position, &username, &changed, &client)
	if errors.Is(err, sql.ErrNoRows) {
		return responseNode{}, nil
	}
	if err != nil {
		return responseNode{}, err
	}
	var ids []int64
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return responseNode{}, err
	}
	body := node("playQueue", fields{"position": position, "username": username, "changedBy": client})
	if changed > 0 {
		body.fields["changed"] = epoch(changed)
	}
	body.groups["entry"] = nil
	for i, id := range ids {
		t, err := q.find(strconv.FormatInt(id, 10))
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return responseNode{}, err
		}
		if i == index {
			body.fields["current"] = strconv.FormatInt(id, 10)
		}
		body.groups["entry"] = append(body.groups["entry"], song(t, "entry"))
	}
	if _, hasCurrent := body.fields["current"]; !hasCurrent && len(body.groups["entry"]) > 0 {
		body.fields["current"] = body.groups["entry"][0].fields["id"]
		body.fields["position"] = 0
	}
	return body, nil
}

func (q request) saveQueue() error {
	ids, err := q.trackIDs(q.values["id"], 1000)
	if err != nil {
		return err
	}
	position, err := intParam(q.values, "position", 0, 0, 1<<31-1)
	if err != nil {
		return err
	}
	index := -1
	if len(ids) > 0 {
		index = 0
	}
	if value := q.values.Get("current"); value != "" {
		id, err := strconv.ParseInt(value, 10, 64)
		if err != nil {
			return errParameter
		}
		index = -1
		for i, candidate := range ids {
			if candidate == id {
				index = i
				break
			}
		}
		if index < 0 {
			return errParameter
		}
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	client := q.values.Get("c")
	if len(client) > 128 {
		return errParameter
	}
	tx, err := q.backend.DB.BeginTx(q.ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int64
	err = tx.QueryRowContext(q.ctx, `INSERT INTO queues(user_id,track_ids,current_index,position_ms,version) VALUES(?,?,?,?,1)
		ON CONFLICT(user_id) DO UPDATE SET track_ids=excluded.track_ids,current_index=excluded.current_index,
		position_ms=excluded.position_ms,version=queues.version+1 RETURNING version`, q.user, string(raw), index, position).Scan(&version)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(q.ctx, `INSERT INTO compat_queue_meta(user_id,changed,changed_by,version) VALUES(?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET changed=excluded.changed,changed_by=excluded.changed_by,version=excluded.version`,
		q.user, time.Now().Unix(), client, version)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func closeRows(rows *sql.Rows) error {
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	return rows.Close()
}
