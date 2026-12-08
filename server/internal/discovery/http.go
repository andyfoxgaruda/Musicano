package discovery

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

type userFunc func(*http.Request) (id int64, admin bool)
type scopedHandler func(http.ResponseWriter, *http.Request, int64)

func (s *Service) Register(mux *http.ServeMux, user func(*http.Request) (id int64, admin bool), visible func(context.Context, int64, int64) bool) {
	const prefix = "/api/v1"
	route := func(method, path string, admin bool, handler scopedHandler) {
		mux.HandleFunc(method+" "+prefix+path, requireUser(user, admin, handler))
	}
	route("GET", "/recommendations", false, s.recommendations)
	route("GET", "/recommendations/explain/{id}", false, s.explain)
	route("POST", "/recommendations/feedback", false, s.writeEvent(visible))
	route("PATCH", "/recommendations/settings", false, s.setRecommendationSettings)
	route("GET", "/discover/home", false, s.discover)
	route("GET", "/similar/{trackId}", false, s.similar)
	route("POST", "/sonic-journey", false, s.sonicJourney)
	route("GET", "/taste-profile", false, s.tasteProfile)
	route("GET", "/mixes", false, s.listMixes)
	route("GET", "/mixes/{id}", false, s.mix)
	route("POST", "/radio/start", false, s.startRadio)
	route("POST", "/radio/{id}/next", false, s.nextRadio)
	route("POST", "/radio/{id}/feedback", false, s.radioFeedback(visible))
	route("POST", "/playback/events", false, s.writeEvent(visible))
	route("GET", "/history", false, s.history)
	route("GET", "/statistics", false, s.statistics)
	route("GET", "/favourites", false, s.favourites)
	route("POST", "/favourites", false, s.addFavourite(visible))
	route("DELETE", "/favourites/{id}", false, s.removeFavourite)
	route("GET", "/analysis/status", true, s.analysisStatus)
	route("GET", "/analysis/jobs", true, s.analysisJobs)
	route("GET", "/analysis/tracks/{id}", true, s.analysisTrack)
	route("POST", "/analysis/start", true, s.setPaused(false))
	route("POST", "/analysis/pause", true, s.setPaused(true))
	route("POST", "/analysis/resume", true, s.setPaused(false))
	route("POST", "/analysis/retry", true, s.retryAnalysis)
}

func requireUser(user userFunc, admin bool, handler scopedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, isAdmin := user(r)
		if id == 0 {
			problem(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if admin && !isAdmin {
			problem(w, http.StatusForbidden, "administrator required")
			return
		}
		handler(w, r, id)
	}
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func problem(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func readJSON(w http.ResponseWriter, r *http.Request, value any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	d.DisallowUnknownFields()
	if err := d.Decode(value); err != nil || d.Decode(new(any)) != io.EOF {
		problem(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func bound(r *http.Request, key string, fallback, minValue, maxValue int) int {
	value, err := strconv.Atoi(r.URL.Query().Get(key))
	if err != nil {
		return fallback
	}
	return min(maxValue, max(minValue, value))
}

func parseID(value string) int64 {
	id, _ := strconv.ParseInt(value, 10, 64)
	return max(0, id)
}

func dbProblem(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		problem(w, http.StatusNotFound, "resource unavailable")
		return
	}
	problem(w, http.StatusInternalServerError, "discovery request failed")
}

func (s *Service) options(r *http.Request, id int64, mode string) (rankingOptions, error) {
	o := rankingOptions{novelty: 1, diversity: 1, mode: mode}
	err := s.db.QueryRowContext(r.Context(), `SELECT discovery,diversity FROM recommendation_settings WHERE user_id=?`, id).Scan(&o.novelty, &o.diversity)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if mode == "discover" || mode == "weekly" {
		o.novelty *= 1.5
	}
	if mode == "sonic" {
		o.diversity = 0
	}
	return o, err
}

func (s *Service) serveRank(w http.ResponseWriter, r *http.Request, userID, seed int64, mode string) {
	options, err := s.options(r, userID, mode)
	if err != nil {
		dbProblem(w, err)
		return
	}
	tracks, err := s.rank(r.Context(), userID, seed, bound(r, "limit", 25, 1, 100), options)
	if err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": tracks})
}

func (s *Service) recommendations(w http.ResponseWriter, r *http.Request, id int64) {
	seed := parseID(r.URL.Query().Get("seed"))
	if seed == 0 && r.URL.Query().Has("seed") {
		problem(w, http.StatusBadRequest, "invalid seed")
		return
	}
	s.serveRank(w, r, id, seed, "station")
}

func (s *Service) discover(w http.ResponseWriter, r *http.Request, id int64) {
	s.serveRank(w, r, id, 0, "discover")
}

func (s *Service) similar(w http.ResponseWriter, r *http.Request, id int64) {
	seed := parseID(r.PathValue("trackId"))
	if seed == 0 {
		problem(w, http.StatusNotFound, "track unavailable")
		return
	}
	s.serveRank(w, r, id, seed, "sonic")
}

var mixes = []struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}{
	{"station", "Personal Station"}, {"discover", "Discover Mix"}, {"daily", "Daily Mix"},
	{"weekly", "Weekly Discovery"}, {"forgotten", "Forgotten Favourites"}, {"hidden", "Hidden Gems"},
	{"unexplored", "Unexplored Music"}, {"calm", "Calm"}, {"energetic", "Energetic"},
}

func (s *Service) listMixes(w http.ResponseWriter, _ *http.Request, _ int64) {
	writeJSON(w, http.StatusOK, map[string]any{"mixes": mixes})
}

func (s *Service) mix(w http.ResponseWriter, r *http.Request, id int64) {
	for _, available := range mixes {
		if available.ID == r.PathValue("id") {
			s.serveRank(w, r, id, 0, available.ID)
			return
		}
	}
	problem(w, http.StatusNotFound, "mix unavailable")
}

func (s *Service) explain(w http.ResponseWriter, r *http.Request, id int64) {
	options, err := s.options(r, id, "station")
	if err != nil {
		dbProblem(w, err)
		return
	}
	tracks, err := s.rank(r.Context(), id, 0, 100, options)
	if err != nil {
		dbProblem(w, err)
		return
	}
	for _, track := range tracks {
		if track.ID == parseID(r.PathValue("id")) {
			writeJSON(w, http.StatusOK, track)
			return
		}
	}
	problem(w, http.StatusNotFound, "track is outside the current personal station")
}

func (s *Service) setRecommendationSettings(w http.ResponseWriter, r *http.Request, id int64) {
	var body struct {
		Discovery *float64 `json:"discovery"`
		Diversity *float64 `json:"diversity"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if (body.Discovery == nil && body.Diversity == nil) ||
		(body.Discovery != nil && (*body.Discovery < 0 || *body.Discovery > 2)) ||
		(body.Diversity != nil && (*body.Diversity < 0 || *body.Diversity > 2)) {
		problem(w, http.StatusBadRequest, "weights must be between 0 and 2")
		return
	}
	_, err := s.db.ExecContext(r.Context(), `INSERT INTO recommendation_settings(user_id,discovery,diversity)
VALUES(?,COALESCE(?,1),COALESCE(?,1)) ON CONFLICT(user_id) DO UPDATE
SET discovery=COALESCE(?,discovery),diversity=COALESCE(?,diversity)`, id, body.Discovery, body.Diversity, body.Discovery, body.Diversity)
	if err != nil {
		dbProblem(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) startRadio(w http.ResponseWriter, r *http.Request, id int64) {
	var body struct {
		SeedID int64 `json:"seed_id"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	options, err := s.options(r, id, "station")
	if err != nil {
		dbProblem(w, err)
		return
	}
	tracks, err := s.rank(r.Context(), id, body.SeedID, bound(r, "limit", 25, 1, 100), options)
	if err != nil {
		dbProblem(w, err)
		return
	}
	var key [16]byte
	rand.Read(key[:])
	keyString := hex.EncodeToString(key[:])
	now := time.Now()
	if _, err := s.db.ExecContext(r.Context(), `DELETE FROM radio_sessions WHERE expires_at < ?`, now.Unix()); err != nil {
		dbProblem(w, err)
		return
	}
	_, err = s.db.ExecContext(r.Context(), `INSERT INTO radio_sessions(id,user_id,seed_id,expires_at)
VALUES(?,?,NULLIF(?,0),?)`, keyString, id, body.SeedID, now.Add(24*time.Hour).Unix())
	if err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": keyString, "tracks": tracks})
}

func (s *Service) radioSeed(r *http.Request, id int64) (seed int64, err error) {
	err = s.db.QueryRowContext(r.Context(), `SELECT COALESCE(seed_id,0) FROM radio_sessions
WHERE id=? AND user_id=? AND expires_at>=?`, r.PathValue("id"), id, time.Now().Unix()).Scan(&seed)
	return seed, err
}

func (s *Service) nextRadio(w http.ResponseWriter, r *http.Request, id int64) {
	seed, err := s.radioSeed(r, id)
	if err != nil {
		dbProblem(w, err)
		return
	}
	s.serveRank(w, r, id, seed, "station")
}
