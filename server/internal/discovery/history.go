package discovery

import (
	"context"
	"net/http"
	"time"
)

type visibility func(context.Context, int64, int64) bool

type playbackEvent struct {
	TrackID    int64  `json:"track_id"`
	Type       string `json:"type"`
	PositionMS int64  `json:"position_ms"`
	Origin     string `json:"origin,omitempty"`
	Source     string `json:"source,omitempty"`
	EventID    string `json:"event_id,omitempty"`
	OccurredAt int64  `json:"occurred_at,omitempty"`
}

func (e *playbackEvent) valid(now time.Time) bool {
	switch e.Type {
	case "start", "progress", "complete", "skip", "replay", "seek", "favourite", "unfavourite", "dislike",
		"playlist_addition", "recommendation_acceptance", "recommendation_dismissal", "manual_selection", "automatic_playback":
	default:
		return false
	}
	switch e.Origin {
	case "", "manual", "automatic", "recommendation":
	default:
		return false
	}
	if e.Source == "" {
		e.Source = "local"
	}
	if e.OccurredAt == 0 {
		e.OccurredAt = now.Unix()
	}
	return e.TrackID > 0 && e.PositionMS >= 0 && e.Source == "local" && len(e.EventID) <= 128 &&
		e.OccurredAt > 0 && e.OccurredAt <= now.Add(time.Minute).Unix()
}

func (s *Service) writeEvent(visible visibility) scopedHandler {
	return func(w http.ResponseWriter, r *http.Request, userID int64) {
		var event playbackEvent
		if !readJSON(w, r, &event) {
			return
		}
		if !event.valid(time.Now()) {
			problem(w, http.StatusBadRequest, "invalid listening event")
			return
		}
		if !visible(r.Context(), userID, event.TrackID) {
			problem(w, http.StatusNotFound, "track unavailable")
			return
		}
		_, err := s.db.ExecContext(r.Context(), `INSERT INTO listening_events(user_id,track_id,kind,position_ms,origin,source,client_id,created_at)
SELECT u.id,t.id,?,?,?,?,NULLIF(?,''),? FROM tracks t JOIN users u ON u.id=?
WHERE `+trackScope+` AND t.id=? ON CONFLICT(user_id,client_id) DO NOTHING`,
			event.Type, event.PositionMS, event.Origin, event.Source, event.EventID, event.OccurredAt, userID, event.TrackID)
		if err != nil {
			dbProblem(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) radioFeedback(visible visibility) scopedHandler {
	return func(w http.ResponseWriter, r *http.Request, id int64) {
		if _, err := s.radioSeed(r, id); err != nil {
			dbProblem(w, err)
			return
		}
		s.writeEvent(visible)(w, r, id)
	}
}

func (s *Service) history(w http.ResponseWriter, r *http.Request, id int64) {
	type entry struct {
		playbackEvent
		ID    int64 `json:"id"`
		Track Track `json:"track"`
	}
	rows, err := s.db.QueryContext(r.Context(), `SELECT e.id,e.kind,e.position_ms,e.origin,e.source,e.created_at,`+trackFields+`
FROM listening_events e JOIN tracks t ON t.id=e.track_id JOIN users u ON u.id=e.user_id
WHERE u.id=? AND `+trackScope+` ORDER BY e.created_at DESC,e.id DESC LIMIT ? OFFSET ?`,
		id, bound(r, "limit", 50, 1, 200), bound(r, "offset", 0, 0, 1000000))
	if err != nil {
		dbProblem(w, err)
		return
	}
	defer rows.Close()
	events := make([]entry, 0)
	for rows.Next() {
		var e entry
		if err := rows.Scan(append([]any{&e.ID, &e.Type, &e.PositionMS, &e.Origin, &e.Source, &e.OccurredAt}, e.Track.dest()...)...); err != nil {
			dbProblem(w, err)
			return
		}
		e.TrackID = e.Track.ID
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (s *Service) statistics(w http.ResponseWriter, r *http.Request, id int64) {
	var result struct {
		Completions              int64 `json:"completions"`
		Skips                    int64 `json:"skips"`
		UniqueTracks             int64 `json:"unique_tracks_completed"`
		UniqueArtists            int64 `json:"unique_artists_completed"`
		RecommendationAccepts    int64 `json:"recommendation_accepts"`
		RecommendationDismissals int64 `json:"recommendation_dismissals"`
	}
	err := s.db.QueryRowContext(r.Context(), `SELECT
COUNT(CASE WHEN e.kind='complete' THEN 1 END),COUNT(CASE WHEN e.kind='skip' THEN 1 END),
COUNT(DISTINCT CASE WHEN e.kind='complete' THEN t.id END),
COUNT(DISTINCT CASE WHEN e.kind='complete' THEN NULLIF(t.artist,'') COLLATE NOCASE END),
COUNT(CASE WHEN e.kind='recommendation_acceptance' THEN 1 END),
COUNT(CASE WHEN e.kind='recommendation_dismissal' THEN 1 END)
FROM listening_events e JOIN tracks t ON t.id=e.track_id JOIN users u ON u.id=e.user_id
WHERE u.id=? AND `+trackScope, id).Scan(&result.Completions, &result.Skips, &result.UniqueTracks, &result.UniqueArtists,
		&result.RecommendationAccepts, &result.RecommendationDismissals)
	if err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Service) favourites(w http.ResponseWriter, r *http.Request, userID int64) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT `+trackFields+`
FROM track_favourites f JOIN tracks t ON t.id=f.track_id JOIN users u ON u.id=f.user_id
WHERE u.id=? AND `+trackScope+` ORDER BY f.created_at DESC,t.id LIMIT ? OFFSET ?`,
		userID, bound(r, "limit", 100, 1, 200), bound(r, "offset", 0, 0, 1000000))
	if err != nil {
		dbProblem(w, err)
		return
	}
	defer rows.Close()
	tracks := make([]Track, 0)
	for rows.Next() {
		var t Track
		if err := rows.Scan(t.dest()...); err != nil {
			dbProblem(w, err)
			return
		}
		tracks = append(tracks, t)
	}
	if err := rows.Err(); err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": tracks})
}

func (s *Service) addFavourite(visible visibility) scopedHandler {
	return func(w http.ResponseWriter, r *http.Request, userID int64) {
		var body struct {
			TrackID int64 `json:"track_id"`
		}
		if !readJSON(w, r, &body) {
			return
		}
		if body.TrackID <= 0 || !visible(r.Context(), userID, body.TrackID) {
			problem(w, http.StatusNotFound, "track unavailable")
			return
		}
		_, err := s.db.ExecContext(r.Context(), `INSERT INTO track_favourites(user_id,track_id,created_at)
SELECT u.id,t.id,? FROM tracks t JOIN users u ON u.id=?
WHERE `+trackScope+` AND t.id=? ON CONFLICT(user_id,track_id) DO NOTHING`, time.Now().Unix(), userID, body.TrackID)
		if err != nil {
			dbProblem(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) removeFavourite(w http.ResponseWriter, r *http.Request, userID int64) {
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM track_favourites WHERE user_id=? AND track_id=?`, userID, parseID(r.PathValue("id"))); err != nil {
		dbProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
