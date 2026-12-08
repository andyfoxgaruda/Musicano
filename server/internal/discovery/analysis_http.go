package discovery

import (
	"database/sql"
	"net/http"
	"os/exec"
)

type analysisRecord struct {
	TrackID  int64     `json:"track_id"`
	State    string    `json:"state"`
	Updated  int64     `json:"updated_at,omitempty"`
	Features *Features `json:"features,omitempty"`
}

func (s *Service) analysisStatus(w http.ResponseWriter, r *http.Request, _ int64) {
	var status struct {
		Enabled       bool   `json:"enabled"`
		Available     bool   `json:"engine_available"`
		Paused        bool   `json:"paused"`
		Model         string `json:"model"`
		Total         int    `json:"total"`
		Ready         int    `json:"ready"`
		Failed        int    `json:"failed"`
		Pending       int    `json:"pending"`
		ActiveTrackID int64  `json:"active_track_id,omitempty"`
	}
	status.Enabled = s.ffmpeg != "" && s.open != nil
	if status.Enabled {
		_, err := exec.LookPath(s.ffmpeg)
		status.Available = err == nil
	}
	status.ActiveTrackID = s.active.Load()
	status.Model = modelVersion
	err := s.db.QueryRowContext(r.Context(), `SELECT
(SELECT paused FROM analysis_control WHERE id=1),
COUNT(*),COUNT(CASE WHEN a.state='ready' THEN 1 END),COUNT(CASE WHEN a.state='failed' THEN 1 END)
FROM tracks t LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=?
WHERE t.available=1 AND t.digest<>''`, modelVersion).Scan(&status.Paused, &status.Total, &status.Ready, &status.Failed)
	if err != nil {
		dbProblem(w, err)
		return
	}
	status.Pending = status.Total - status.Ready - status.Failed
	writeJSON(w, http.StatusOK, status)
}

func (s *Service) analysisJobs(w http.ResponseWriter, r *http.Request, _ int64) {
	rows, err := s.db.QueryContext(r.Context(), `SELECT t.id,COALESCE(a.state,'pending'),COALESCE(a.updated_at,0)
FROM tracks t LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=?
WHERE t.available=1 AND t.digest<>'' ORDER BY t.id LIMIT ? OFFSET ?`, modelVersion,
		bound(r, "limit", 50, 1, 200), bound(r, "offset", 0, 0, 1000000))
	if err != nil {
		dbProblem(w, err)
		return
	}
	defer rows.Close()
	jobs := make([]analysisRecord, 0)
	for rows.Next() {
		var record analysisRecord
		if err := rows.Scan(&record.TrackID, &record.State, &record.Updated); err != nil {
			dbProblem(w, err)
			return
		}
		if record.State == "pending" && record.TrackID == s.active.Load() {
			record.State = "active"
		}
		jobs = append(jobs, record)
	}
	if err := rows.Err(); err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobs})
}

func (s *Service) analysisTrack(w http.ResponseWriter, r *http.Request, _ int64) {
	var record analysisRecord
	var encoded sql.NullString
	err := s.db.QueryRowContext(r.Context(), `SELECT t.id,COALESCE(a.state,'pending'),COALESCE(a.updated_at,0),a.vector
FROM tracks t LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=? WHERE t.id=? AND t.available=1`,
		modelVersion, parseID(r.PathValue("id"))).Scan(&record.TrackID, &record.State, &record.Updated, &encoded)
	if err != nil {
		dbProblem(w, err)
		return
	}
	record.Features = decodeFeatures(encoded)
	if record.State == "pending" && record.TrackID == s.active.Load() {
		record.State = "active"
	}
	writeJSON(w, http.StatusOK, record)
}

func (s *Service) setPaused(paused bool) scopedHandler {
	return func(w http.ResponseWriter, r *http.Request, _ int64) {
		if _, err := s.db.ExecContext(r.Context(), `UPDATE analysis_control SET paused=? WHERE id=1`, paused); err != nil {
			dbProblem(w, err)
			return
		}
		s.Notify()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Service) retryAnalysis(w http.ResponseWriter, r *http.Request, _ int64) {
	trackID := parseID(r.URL.Query().Get("track_id"))
	if trackID == 0 && r.URL.Query().Has("track_id") {
		problem(w, http.StatusBadRequest, "invalid track id")
		return
	}
	_, err := s.db.ExecContext(r.Context(), `DELETE FROM audio_analysis WHERE model=? AND (
(?=0 AND state='failed') OR (?<>0 AND digest=(SELECT digest FROM tracks WHERE id=?)))`, modelVersion, trackID, trackID, trackID)
	if err != nil {
		dbProblem(w, err)
		return
	}
	s.Notify()
	w.WriteHeader(http.StatusNoContent)
}
