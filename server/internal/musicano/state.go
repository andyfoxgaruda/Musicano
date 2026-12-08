package musicano

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

type queueState struct {
	TrackIDs   []int64 `json:"track_ids"`
	Index      int     `json:"index"`
	PositionMS int64   `json:"position_ms"`
	Version    int64   `json:"version"`
}

func (a *App) readQueue(w http.ResponseWriter, r *http.Request) {
	user := actor(r).ID
	queue := queueState{TrackIDs: []int64{}, Index: -1}
	var encoded string
	err := a.db.QueryRowContext(r.Context(), "SELECT track_ids,current_index,position_ms,version FROM queues WHERE user_id=?", user).
		Scan(&encoded, &queue.Index, &queue.PositionMS, &queue.Version)
	if errors.Is(err, sql.ErrNoRows) {
		jsonResponse(w, 200, queue)
		return
	}
	if err == nil {
		err = json.Unmarshal([]byte(encoded), &queue.TrackIDs)
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	items := []int64{}
	current := -1
	for index, id := range queue.TrackIDs {
		if !a.visible(r.Context(), user, id) {
			continue
		}
		if index == queue.Index {
			current = len(items)
		}
		items = append(items, id)
	}
	if current < 0 {
		queue.PositionMS = 0
	}
	queue.TrackIDs, queue.Index = items, current
	jsonResponse(w, 200, queue)
}

func (a *App) writeQueue(w http.ResponseWriter, r *http.Request) {
	var next queueState
	if !decode(w, r, &next) {
		return
	}
	if len(next.TrackIDs) > 1000 || next.Index < -1 || next.Index >= len(next.TrackIDs) || next.PositionMS < 0 || next.Version < 0 {
		jsonError(w, 400, "invalid queue state")
		return
	}
	if next.TrackIDs == nil {
		next.TrackIDs = []int64{}
	}
	user := actor(r).ID
	if !a.validateTracks(w, r, user, next.TrackIDs) {
		return
	}
	encoded, err := json.Marshal(next.TrackIDs)
	if err != nil {
		a.failure(w, err)
		return
	}
	if next.Version == 0 {
		err = a.db.QueryRowContext(r.Context(), `
		 INSERT INTO queues(user_id,track_ids,current_index,position_ms,version)
		 VALUES(?,?,?,?,1) ON CONFLICT DO NOTHING RETURNING version`, user, string(encoded), next.Index, next.PositionMS).Scan(&next.Version)
	} else {
		err = a.db.QueryRowContext(r.Context(), `
		 UPDATE queues SET track_ids=?,current_index=?,position_ms=?,version=version+1
		 WHERE user_id=? AND version=? RETURNING version`, string(encoded), next.Index, next.PositionMS, user, next.Version).Scan(&next.Version)
	}
	if errors.Is(err, sql.ErrNoRows) {
		jsonError(w, 409, "queue changed on another device")
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, next)
}

func (a *App) validateTracks(w http.ResponseWriter, r *http.Request, user int64, ids []int64) bool {
	seen := map[int64]bool{}
	for _, id := range ids {
		if seen[id] {
			continue
		}
		if !a.visible(r.Context(), user, id) {
			jsonError(w, 404, "a track is unavailable")
			return false
		}
		seen[id] = true
	}
	return true
}

type playlist struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Version int64  `json:"version"`
}
type playlistItem struct {
	ID       int64 `json:"id"`
	TrackID  int64 `json:"track_id"`
	Position int   `json:"position"`
}

func (a *App) playlistList(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	rows, err := a.db.QueryContext(r.Context(), "SELECT id,name,version FROM playlists WHERE user_id=? ORDER BY name COLLATE NOCASE,id LIMIT ? OFFSET ?", actor(r).ID, limit, offset)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	items := []playlist{}
	for rows.Next() {
		var item playlist
		if err = rows.Scan(&item.ID, &item.Name, &item.Version); err != nil {
			a.failure(w, err)
			return
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"playlists": items})
}

func validPlaylist(name string) bool { return len(name) <= 256 && strings.TrimSpace(name) != "" }

func (a *App) newPlaylist(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &input) {
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if !validPlaylist(input.Name) {
		jsonError(w, 400, "invalid playlist name")
		return
	}
	item := playlist{Name: input.Name, Version: 1}
	err := a.db.QueryRowContext(r.Context(), "INSERT INTO playlists(user_id,name,created_at) VALUES(?,?,?) RETURNING id", actor(r).ID, item.Name, time.Now().Unix()).Scan(&item.ID)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 201, item)
}

func (a *App) playlistDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	user := actor(r).ID
	tx, err := a.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		a.failure(w, err)
		return
	}
	defer tx.Rollback()
	var p playlist
	err = tx.QueryRowContext(r.Context(), "SELECT id,name,version FROM playlists WHERE id=? AND user_id=?", id, user).Scan(&p.ID, &p.Name, &p.Version)
	if err != nil {
		a.failure(w, err)
		return
	}
	_, active := a.activeLibraries()
	rows, err := tx.QueryContext(r.Context(), `
		SELECT playlist_items.id,track_id,position FROM playlist_items JOIN tracks ON track_id=tracks.id
		WHERE playlist_id=? AND available=1 AND library_id IN `+active+" AND "+readable+
		" ORDER BY position,playlist_items.id", id, user, user)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	items := []playlistItem{}
	for rows.Next() {
		var item playlistItem
		if err = rows.Scan(&item.ID, &item.TrackID, &item.Position); err != nil {
			a.failure(w, err)
			return
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, struct {
		playlist
		Items []playlistItem `json:"items"`
	}{p, items})
}

func (a *App) changePlaylist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	var input struct {
		Name          *string  `json:"name"`
		Version       int64    `json:"version"`
		TrackIDs      *[]int64 `json:"track_ids"`
		AppendTrackID *int64   `json:"append_track_id"`
	}
	if !decode(w, r, &input) {
		return
	}
	user := actor(r).ID
	if input.Version < 1 || (input.Name == nil && input.TrackIDs == nil && input.AppendTrackID == nil) ||
		(input.TrackIDs != nil && input.AppendTrackID != nil) ||
		(input.Name != nil && !validPlaylist(*input.Name)) || (input.TrackIDs != nil && len(*input.TrackIDs) > 5000) {
		jsonError(w, 400, "invalid playlist update")
		return
	}
	if input.TrackIDs != nil && !a.validateTracks(w, r, user, *input.TrackIDs) {
		return
	}
	if input.AppendTrackID != nil && !a.validateTracks(w, r, user, []int64{*input.AppendTrackID}) {
		return
	}
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer tx.Rollback()
	var item playlist
	err = tx.QueryRowContext(r.Context(), `
		UPDATE playlists SET name=COALESCE(?,name),version=version+1
		WHERE id=? AND user_id=? AND version=? RETURNING id,name,version`, input.Name, id, user, input.Version).
		Scan(&item.ID, &item.Name, &item.Version)
	if errors.Is(err, sql.ErrNoRows) {
		jsonError(w, 409, "playlist unavailable or changed on another device")
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	if input.TrackIDs != nil {
		if _, err = tx.ExecContext(r.Context(), "DELETE FROM playlist_items WHERE playlist_id=?", id); err != nil {
			a.failure(w, err)
			return
		}
		for position, trackID := range *input.TrackIDs {
			if _, err = tx.ExecContext(r.Context(), "INSERT INTO playlist_items(playlist_id,track_id,position) VALUES(?,?,?)", id, trackID, position); err != nil {
				a.failure(w, err)
				return
			}
		}
	}
	if input.AppendTrackID != nil {
		result, err := tx.ExecContext(r.Context(), `INSERT INTO playlist_items(playlist_id,track_id,position)
			SELECT ?,?,COALESCE(MAX(position)+1,0) FROM playlist_items WHERE playlist_id=? HAVING COUNT(*)<5000`,
			id, *input.AppendTrackID, id)
		if err != nil {
			a.failure(w, err)
			return
		}
		if count, err := result.RowsAffected(); err != nil || count != 1 {
			jsonError(w, 409, "playlist is full")
			return
		}
	}
	if err = tx.Commit(); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, item)
}

func (a *App) deletePlaylist(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	version := intValue(r.URL.Query().Get("version"))
	if version < 1 {
		jsonError(w, 400, "playlist version is required")
		return
	}
	result, err := a.db.ExecContext(r.Context(), "DELETE FROM playlists WHERE id=? AND user_id=? AND version=?", id, actor(r).ID, version)
	if err != nil {
		a.failure(w, err)
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		jsonError(w, 409, "playlist unavailable or changed on another device")
		return
	}
	w.WriteHeader(204)
}
