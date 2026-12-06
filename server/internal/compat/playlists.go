package compat

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

const maxPlaylistTracks = 2000

type playlist struct {
	id, created, changed, version, count, duration int64
	name, owner, comment                           string
	public                                         bool
}

const playlistsQuery = `SELECT p.id,p.name,u.username,p.created_at,COALESCE(m.changed,p.created_at),p.version,
  COALESCE(m.comment,''),COALESCE(m.public,0),
  count(t.id),COALESCE(sum(t.duration_ms),0)
 FROM playlists p JOIN users u ON u.id=p.user_id LEFT JOIN compat_playlist_meta m ON m.playlist_id=p.id
 LEFT JOIN playlist_items i ON i.playlist_id=p.id
 LEFT JOIN tracks t ON t.id=i.track_id AND t.available=1 AND
  (? OR EXISTS (SELECT 1 FROM library_permissions a WHERE a.user_id=? AND a.library_id=t.library_id))
 WHERE (p.user_id=? OR m.public=1)`

type rowScanner interface{ Scan(...any) error }

func readPlaylist(row rowScanner) (playlist, error) {
	var p playlist
	err := row.Scan(&p.id, &p.name, &p.owner, &p.created, &p.changed, &p.version, &p.comment, &p.public, &p.count, &p.duration)
	return p, err
}

func (p playlist) wire() responseNode {
	attrs := fields{"id": strconv.FormatInt(p.id, 10), "name": p.name, "owner": p.owner, "public": p.public,
		"created": epoch(p.created), "changed": epoch(p.changed), "songCount": p.count, "duration": p.duration / 1000}
	if p.comment != "" {
		attrs["comment"] = p.comment
	}
	return node("playlist", attrs)
}

func (q request) playlists(name string) (responseNode, error) {
	if q.backend.DB == nil {
		return responseNode{}, errUnsupported
	}
	switch name {
	case "getPlaylists":
		return q.listPlaylists()
	case "getPlaylist":
		id, err := parseID(q.values.Get("id"))
		if err != nil {
			return responseNode{}, err
		}
		return q.readPlaylist(id)
	case "createPlaylist":
		id, err := q.updatePlaylist(true)
		if err != nil {
			return responseNode{}, err
		}
		return q.readPlaylist(id)
	case "updatePlaylist":
		_, err := q.updatePlaylist(false)
		return responseNode{}, err
	case "deletePlaylist":
		id, err := parseID(q.values.Get("id"))
		if err != nil {
			return responseNode{}, err
		}
		result, err := q.backend.DB.ExecContext(q.ctx, "DELETE FROM playlists WHERE id=? AND user_id=?", id, q.user)
		if err != nil {
			return responseNode{}, err
		}
		n, err := result.RowsAffected()
		if err == nil && n == 0 {
			err = errNotFound
		}
		return responseNode{}, err
	default:
		return responseNode{}, errUnsupported
	}
}

func parseID(raw string) (int64, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return 0, errParameter
	}
	return id, nil
}

func (q request) listPlaylists() (responseNode, error) {
	body := node("playlists", nil)
	body.groups["playlist"] = nil
	matchOwner := q.values.Get("username")
	rows, err := q.backend.DB.QueryContext(q.ctx, playlistsQuery+`
		AND (?='' OR u.username=? COLLATE NOCASE) GROUP BY p.id ORDER BY p.name COLLATE NOCASE,p.id`,
		q.admin, q.user, q.user, matchOwner, matchOwner)
	if err != nil {
		return responseNode{}, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := readPlaylist(rows)
		if err != nil {
			return responseNode{}, err
		}
		body.groups["playlist"] = append(body.groups["playlist"], p.wire())
	}
	return body, rows.Err()
}

func (q request) readPlaylist(id int64) (responseNode, error) {
	p, err := readPlaylist(q.backend.DB.QueryRowContext(q.ctx, playlistsQuery+" AND p.id=? GROUP BY p.id", q.admin, q.user, q.user, id))
	if errors.Is(err, sql.ErrNoRows) {
		return responseNode{}, errNotFound
	}
	if err != nil {
		return responseNode{}, err
	}
	body := p.wire()
	body.groups["entry"] = nil
	rows, err := q.backend.DB.QueryContext(q.ctx, "SELECT track_id FROM playlist_items WHERE playlist_id=? ORDER BY position,id", id)
	if err != nil {
		return responseNode{}, err
	}
	var ref []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return responseNode{}, err
		}
		ref = append(ref, id)
	}
	if err := closeRows(rows); err != nil {
		return responseNode{}, err
	}
	var duration int64
	for _, id := range ref {
		t, err := q.find(strconv.FormatInt(id, 10))
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return responseNode{}, err
		}
		body.groups["entry"] = append(body.groups["entry"], song(t, "entry"))
		duration += t.DurationMS
	}
	body.fields["songCount"] = len(body.groups["entry"])
	body.fields["duration"] = duration / 1000
	return body, nil
}

func (q request) updatePlaylist(replace bool) (int64, error) {
	var id int64
	var err error
	if value := q.values.Get("playlistId"); value != "" {
		id, err = parseID(value)
		if err != nil {
			return 0, err
		}
	}
	if !replace && id == 0 {
		return 0, errParameter
	}
	name := strings.TrimSpace(q.values.Get("name"))
	if (id == 0 || q.values.Has("name")) && (name == "" || len(name) > 255) {
		return 0, errParameter
	}
	comment := q.values.Get("comment")
	if len(comment) > 4096 {
		return 0, errParameter
	}
	var public bool
	if q.values.Has("public") {
		public, err = strconv.ParseBool(q.values.Get("public"))
		if err != nil {
			return 0, errParameter
		}
	}
	add := "songIdToAdd"
	if replace {
		add = "songId"
	}
	ids, err := q.trackIDs(q.values[add], maxPlaylistTracks)
	if err != nil {
		return 0, err
	}
	remove := map[int]bool{}
	for _, raw := range q.values["songIndexToRemove"] {
		index, err := strconv.Atoi(raw)
		if err != nil || index < 0 || index >= maxPlaylistTracks {
			return 0, errParameter
		}
		remove[index] = true
	}
	tx, err := q.backend.DB.BeginTx(q.ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	if id == 0 {
		err = tx.QueryRowContext(q.ctx, "INSERT INTO playlists(user_id,name,created_at) VALUES(?,?,?) RETURNING id", q.user, name, now).Scan(&id)
	} else {
		var version int64
		err = tx.QueryRowContext(q.ctx, `UPDATE playlists SET name=CASE WHEN ?<>'' THEN ? ELSE name END,
			version=version+1 WHERE id=? AND user_id=? RETURNING version`, name, name, id, q.user).Scan(&version)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNotFound
	}
	if err != nil {
		return 0, err
	}
	if err := q.editItems(tx, id, ids, remove, replace); err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(q.ctx, `INSERT INTO compat_playlist_meta(playlist_id,changed,comment,public) VALUES(?,?,?,?)
		ON CONFLICT(playlist_id) DO UPDATE SET changed=excluded.changed,
		comment=CASE WHEN ? THEN excluded.comment ELSE compat_playlist_meta.comment END,
		public=CASE WHEN ? THEN excluded.public ELSE compat_playlist_meta.public END`,
		id, now, comment, public, q.values.Has("comment"), q.values.Has("public"))
	if err != nil {
		return 0, err
	}
	return id, tx.Commit()
}

func (q request) editItems(tx *sql.Tx, id int64, add []int64, remove map[int]bool, replace bool) error {
	if replace {
		if _, err := tx.ExecContext(q.ctx, "DELETE FROM playlist_items WHERE playlist_id=?", id); err != nil {
			return err
		}
	}
	rows, err := tx.QueryContext(q.ctx, `SELECT i.id,t.available AND (? OR EXISTS
		(SELECT 1 FROM library_permissions p WHERE p.user_id=? AND p.library_id=t.library_id))
		FROM playlist_items i JOIN tracks t ON t.id=i.track_id WHERE i.playlist_id=? ORDER BY i.position,i.id`, q.admin, q.user, id)
	if err != nil {
		return err
	}
	var keep, deleted []int64
	visibleIndex := 0
	for rows.Next() {
		var rowID int64
		var visible bool
		if err := rows.Scan(&rowID, &visible); err != nil {
			_ = rows.Close()
			return err
		}
		if visible && remove[visibleIndex] {
			deleted = append(deleted, rowID)
		} else {
			keep = append(keep, rowID)
		}
		if visible {
			visibleIndex++
		}
	}
	if err := closeRows(rows); err != nil {
		return err
	}
	if len(deleted) != len(remove) || len(keep)+len(add) > maxPlaylistTracks {
		return errParameter
	}
	for _, rowID := range deleted {
		if _, err := tx.ExecContext(q.ctx, "DELETE FROM playlist_items WHERE id=?", rowID); err != nil {
			return err
		}
	}
	for index, rowID := range keep {
		if _, err := tx.ExecContext(q.ctx, "UPDATE playlist_items SET position=? WHERE id=?", index, rowID); err != nil {
			return err
		}
	}
	for index, trackID := range add {
		if _, err := tx.ExecContext(q.ctx, "INSERT INTO playlist_items(playlist_id,track_id,position) VALUES(?,?,?)", id, trackID, len(keep)+index); err != nil {
			return err
		}
	}
	return nil
}
