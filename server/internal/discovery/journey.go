package discovery

import (
	"context"
	"database/sql"
	"net/http"
	"time"
)

type SonicStep struct {
	Track
	Similarity float64 `json:"similarity"`
}

// SonicJourney tries one intermediate recording. A bridge is added only if
// both transitions improve on the direct transition, using the same feature
// similarity as the local recommender.
func (s *Service) SonicJourney(ctx context.Context, userID, from, to int64) ([]SonicStep, error) {
	start, err := s.sonicExample(ctx, userID, from)
	if err != nil {
		return nil, err
	}
	end, err := s.sonicExample(ctx, userID, to)
	if err != nil {
		return nil, err
	}
	steps := []SonicStep{{Track: start.Track, Similarity: 1}}
	if from == to {
		return steps, nil
	}
	threshold := sonicSimilarity(start.features, end.features)
	endSimilarity := threshold
	rows, err := s.db.QueryContext(ctx, `SELECT `+trackFields+`,a.vector
FROM tracks t JOIN users u ON u.id=? JOIN audio_analysis a ON a.digest=t.digest AND a.model=? AND a.state='ready'
WHERE `+trackScope+` AND t.id<>? AND t.id<>? ORDER BY t.id`, userID, modelVersion, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bridge SonicStep
	for rows.Next() {
		var track Track
		var encoded sql.NullString
		if err := rows.Scan(append(track.dest(), &encoded)...); err != nil {
			return nil, err
		}
		f := decodeFeatures(encoded)
		if f == nil {
			continue
		}
		first, second := sonicSimilarity(start.features, f), sonicSimilarity(f, end.features)
		if min(first, second) > threshold+0.001 {
			threshold = min(first, second)
			bridge = SonicStep{Track: track, Similarity: first}
			endSimilarity = second
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if bridge.ID != 0 {
		steps = append(steps, bridge)
	}
	return append(steps, SonicStep{Track: end.Track, Similarity: endSimilarity}), nil
}

func (s *Service) sonicExample(ctx context.Context, userID, trackID int64) (example, error) {
	var e example
	var encoded sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT `+trackFields+`,a.vector
FROM tracks t JOIN users u ON u.id=? JOIN audio_analysis a ON a.digest=t.digest AND a.model=? AND a.state='ready'
WHERE `+trackScope+` AND t.id=?`, userID, modelVersion, trackID).Scan(append(e.dest(), &encoded)...)
	if err != nil {
		return e, err
	}
	e.features = decodeFeatures(encoded)
	if e.features == nil {
		return e, sql.ErrNoRows
	}
	return e, nil
}

func (s *Service) sonicJourney(w http.ResponseWriter, r *http.Request, userID int64) {
	var body struct {
		From int64 `json:"from_track_id"`
		To   int64 `json:"to_track_id"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.From <= 0 || body.To <= 0 {
		problem(w, http.StatusBadRequest, "start and end track ids are required")
		return
	}
	steps, err := s.SonicJourney(r.Context(), userID, body.From, body.To)
	if err != nil {
		dbProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tracks": steps})
}

func (s *Service) tasteProfile(w http.ResponseWriter, r *http.Request, userID int64) {
	examples, _, err := s.loadExamples(r.Context(), userID, 0, time.Now())
	if err != nil {
		dbProblem(w, err)
		return
	}
	type influence struct {
		Track
		Weight   float64 `json:"weight"`
		Analyzed bool    `json:"analyzed"`
	}
	result := make([]influence, 0, len(examples))
	for _, e := range examples {
		result = append(result, influence{Track: e.Track, Weight: e.weight, Analyzed: e.features != nil})
	}
	writeJSON(w, http.StatusOK, map[string]any{"examples": result})
}
