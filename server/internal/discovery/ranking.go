package discovery

import (
	"container/heap"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"time"
)

const trackFields = `t.id,t.title,t.artist,t.album,t.genre,t.format,t.artwork,t.duration_ms,t.sample_rate,t.bit_depth,t.bitrate`
const trackScope = `t.available=1 AND (u.role='admin' OR EXISTS(
SELECT 1 FROM library_permissions p WHERE p.user_id=u.id AND p.library_id=t.library_id))`

type Track struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	Artist     string `json:"artist"`
	Album      string `json:"album"`
	Genre      string `json:"genre"`
	Format     string `json:"format"`
	Artwork    bool   `json:"artwork"`
	DurationMS int64  `json:"duration_ms"`
	SampleRate int    `json:"sample_rate"`
	BitDepth   int    `json:"bit_depth"`
	Bitrate    int    `json:"bitrate"`
	Reason     string `json:"reason,omitempty"`
}

func (t *Track) dest() []any {
	return []any{&t.ID, &t.Title, &t.Artist, &t.Album, &t.Genre, &t.Format, &t.Artwork, &t.DurationMS, &t.SampleRate, &t.BitDepth, &t.Bitrate}
}

type example struct {
	Track
	features *Features
	weight   float64
}

type candidate struct {
	Track
	features       *Features
	digest         string
	plays          int
	lastPlay       int64
	skips          int
	negative       int
	favorite       bool
	lastSkip       int64
	score          float64
	reason         string
	referenceTitle string
}

type candidateHeap []candidate

func (h candidateHeap) Len() int           { return len(h) }
func (h candidateHeap) Less(i, j int) bool { return h[i].score < h[j].score }
func (h candidateHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *candidateHeap) Push(x any)        { *h = append(*h, x.(candidate)) }
func (h *candidateHeap) Pop() any {
	items := *h
	last := items[len(items)-1]
	*h = items[:len(items)-1]
	return last
}

type rankingOptions struct {
	novelty   float64
	diversity float64
	mode      string
}

func (s *Service) Recommendations(ctx context.Context, userID, seedID int64, limit int) ([]Track, error) {
	return s.rank(ctx, userID, seedID, limit, rankingOptions{novelty: 1, diversity: 1})
}

func (s *Service) rank(ctx context.Context, userID, seedID int64, limit int, options rankingOptions) ([]Track, error) {
	now := time.Now()
	limit = min(100, max(1, limit))
	examples, seed, err := s.loadExamples(ctx, userID, seedID, now)
	if err != nil {
		return nil, err
	}
	if seed == nil && (options.mode == "station" || options.mode == "") {
		seed, err = s.recentReference(ctx, userID, now)
		if err != nil {
			return nil, err
		}
	}
	rows, err := s.db.QueryContext(ctx, `
WITH signals AS (
  SELECT track_id,
    SUM(CASE WHEN kind='complete' THEN 1 ELSE 0 END) plays,
    MAX(CASE WHEN kind IN ('start','complete','replay') THEN created_at ELSE 0 END) last_play,
    SUM(CASE WHEN kind='skip' AND created_at>=? THEN 1 ELSE 0 END) skips,
    MAX(CASE WHEN kind='skip' THEN created_at ELSE 0 END) last_skip,
    SUM(CASE WHEN kind IN ('dislike','recommendation_dismissal') AND created_at>=? THEN 1 ELSE 0 END) negative
  FROM listening_events WHERE user_id=? GROUP BY track_id
)
SELECT `+trackFields+`,t.digest,a.vector,COALESCE(h.plays,0),COALESCE(h.last_play,0),
       COALESCE(h.skips,0),COALESCE(h.last_skip,0),COALESCE(h.negative,0),f.track_id IS NOT NULL
FROM tracks t JOIN users u ON u.id=?
LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=? AND a.state='ready'
LEFT JOIN signals h ON h.track_id=t.id
LEFT JOIN track_favourites f ON f.track_id=t.id AND f.user_id=u.id
WHERE `+trackScope+` AND t.id<>?`, now.AddDate(0, 0, -30).Unix(), now.AddDate(0, -3, 0).Unix(), userID, userID, modelVersion, seedID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	queue := make(candidateHeap, 0, max(160, limit*8))
	for rows.Next() {
		var c candidate
		var encoded sql.NullString
		err := rows.Scan(append(c.dest(), &c.digest, &encoded, &c.plays, &c.lastPlay, &c.skips, &c.lastSkip, &c.negative, &c.favorite)...)
		if err != nil {
			return nil, err
		}
		c.features = decodeFeatures(encoded)
		if !rankCandidate(&c, examples, seed, now, options) {
			continue
		}
		if len(queue) < cap(queue) {
			heap.Push(&queue, c)
		} else if c.score > queue[0].score {
			queue[0] = c
			heap.Fix(&queue, 0)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return diverse(queue, limit, options.diversity), nil
}

func (s *Service) loadExamples(ctx context.Context, userID, seedID int64, now time.Time) ([]example, *example, error) {
	var seed *example
	if seedID != 0 {
		var reference example
		var encoded sql.NullString
		err := s.db.QueryRowContext(ctx, `SELECT `+trackFields+`,a.vector FROM tracks t JOIN users u ON u.id=?
LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=? AND a.state='ready' WHERE `+trackScope+` AND t.id=?`,
			userID, modelVersion, seedID).Scan(append(reference.dest(), &encoded)...)
		if err != nil {
			return nil, nil, err
		}
		reference.features, reference.weight = decodeFeatures(encoded), 1
		seed = &reference
	}
	rows, err := s.db.QueryContext(ctx, `
WITH positive AS (
  SELECT track_id,CASE WHEN created_at>=? THEN 1.0 ELSE 0.9 END weight,created_at
    FROM listening_events WHERE user_id=? AND (kind IN ('replay','recommendation_acceptance','playlist_addition')
      OR (kind='complete' AND origin<>'automatic'))
  UNION ALL SELECT track_id,1.05,created_at FROM track_favourites WHERE user_id=?
  UNION ALL SELECT pi.track_id,0.8,p.created_at FROM playlist_items pi JOIN playlists p ON p.id=pi.playlist_id WHERE p.user_id=?
), positive_tracks AS (
  SELECT track_id,MAX(weight) weight,MAX(created_at) last FROM positive GROUP BY track_id
)
SELECT `+trackFields+`,a.vector,p.weight FROM tracks t JOIN users u ON u.id=?
JOIN positive_tracks p ON p.track_id=t.id
LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=? AND a.state='ready'
WHERE `+trackScope+` ORDER BY p.weight DESC,p.last DESC,t.id LIMIT 30`,
		now.AddDate(0, 0, -14).Unix(), userID, userID, userID, userID, modelVersion)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var examples []example
	for rows.Next() {
		var e example
		var encoded sql.NullString
		if err := rows.Scan(append(e.dest(), &encoded, &e.weight)...); err != nil {
			return nil, nil, err
		}
		e.features = decodeFeatures(encoded)
		examples = append(examples, e)
	}
	return examples, seed, rows.Err()
}

func decodeFeatures(encoded sql.NullString) *Features {
	var f Features
	if !encoded.Valid || json.Unmarshal([]byte(encoded.String), &f) != nil {
		return nil
	}
	return &f
}

func (s *Service) recentReference(ctx context.Context, userID int64, now time.Time) (*example, error) {
	var reference example
	var encoded sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT `+trackFields+`,a.vector
FROM listening_events e JOIN tracks t ON t.id=e.track_id JOIN users u ON u.id=e.user_id
LEFT JOIN audio_analysis a ON a.digest=t.digest AND a.model=? AND a.state='ready'
WHERE `+trackScope+` AND u.id=? AND e.created_at>=?
  AND (e.kind='manual_selection' OR (e.kind='complete' AND e.origin<>'automatic'))
ORDER BY e.created_at DESC,e.id DESC LIMIT 1`, modelVersion, userID, now.Add(-45*time.Minute).Unix()).
		Scan(append(reference.dest(), &encoded)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reference.features = decodeFeatures(encoded)
	return &reference, nil
}

func rankCandidate(c *candidate, examples []example, seed *example, now time.Time, options rankingOptions) bool {
	if c.negative > 0 || (options.mode == "forgotten" && (!c.favorite || c.lastPlay > now.AddDate(0, 0, -30).Unix())) ||
		(options.mode == "hidden" && c.plays > 1) || (options.mode == "unexplored" && c.plays > 0) {
		return false
	}
	if options.mode == "sonic" && (seed == nil || seed.features == nil || c.features == nil) {
		return false
	}
	mood := options.mode == "calm" || options.mode == "energetic"
	if mood && c.features == nil {
		return false
	}
	var best float64
	var reference string
	var soundsLike bool
	for _, e := range examples {
		score, sonic := similarity(c, &e)
		if weighted := score * e.weight; weighted > best {
			best, reference, soundsLike = weighted, e.Title, sonic
		}
	}
	c.score = best * 0.52
	if best > 0.1 {
		c.reason, c.referenceTitle = "Related to ", reference
		if soundsLike {
			c.reason = "Sounds like "
		}
	}
	if seed != nil && seed.ID != c.ID {
		if options.mode == "sonic" {
			c.score = sonicSimilarity(c.features, seed.features)
			c.reason, c.referenceTitle = "Sounds like ", seed.Title
			return true
		}
		score, sonic := similarity(c, seed)
		c.score += 0.50 * score
		if score > 0.1 {
			c.reason, c.referenceTitle = "Related to ", seed.Title
			if sonic {
				c.reason = "Sounds like "
			}
		}
	}
	if c.plays == 0 {
		c.score += 0.17 * options.novelty
		if c.reason == "" {
			c.reason = "Unexplored in your library"
		}
	}
	if c.favorite {
		c.score += 0.06
		if c.lastPlay < now.AddDate(0, 0, -30).Unix() {
			c.score += 0.08
			if c.reason == "" || options.mode == "forgotten" {
				c.reason, c.referenceTitle = "A forgotten favourite", ""
			}
		}
	}
	if c.lastPlay > 0 {
		days := max(0, now.Sub(time.Unix(c.lastPlay, 0)).Hours()/24)
		c.score -= 0.30 * math.Exp(-days/4)
		c.score -= min(0.17, 0.032*math.Log1p(float64(c.plays)))
	}
	c.score -= min(0.26, 0.065*float64(c.skips))
	if c.lastSkip > now.Add(-12*time.Hour).Unix() {
		c.score -= 0.11
	}
	// Stable rotation breaks ties across tracks with identical signals and lets
	// an empty history explore more than the first page of the catalogue.
	day := now.Unix() / 86400
	if options.mode == "weekly" {
		day /= 7
	}
	key := uint64(c.ID) ^ uint64(day)
	key = (key ^ (key >> 30)) * 0xbf58476d1ce4e5b9
	key = (key ^ (key >> 27)) * 0x94d049bb133111eb
	c.score += 0.015 * float64((key^(key>>31))&0xffff) / 65535
	if mood {
		energy := min(1, c.features.Energy*3)
		activity := 0.55*energy + 0.25*c.features.Pulse + 0.20*c.features.Brightness
		if options.mode == "calm" {
			c.score += 1.1 * (1 - activity)
			c.reason, c.referenceTitle = "Lower energy and pulse", ""
		} else {
			c.score += 1.1 * activity
			c.reason, c.referenceTitle = "Higher energy and pulse", ""
		}
	}
	if c.reason == "" {
		c.reason = "From your library"
	}
	return true
}

func similarity(track *candidate, e *example) (float64, bool) {
	metadata := 0.0
	if sameLabel(track.Genre, e.Genre) {
		metadata += 0.2
	}
	if sameLabel(track.Artist, e.Artist) {
		metadata += 0.24
	}
	if sameLabel(track.Album, e.Album) && sameLabel(track.Artist, e.Artist) {
		metadata += 0.1
	}
	if track.features == nil || e.features == nil {
		return metadata, false
	}
	return 0.9*sonicSimilarity(track.features, e.features) + 0.1*metadata, true
}

func sameLabel(a, b string) bool { return a != "" && strings.EqualFold(a, b) }

// FeatureSimilarity compares two descriptors generated by the same model.
func FeatureSimilarity(a, b *Features) (float64, bool) {
	if a == nil || b == nil {
		return 0, false
	}
	score := sonicSimilarity(a, b)
	return score, !math.IsNaN(score) && !math.IsInf(score, 0)
}

func sonicSimilarity(a, b *Features) float64 {
	var spectral float64
	for i := range a.Bands {
		spectral += math.Pow(math.Sqrt(a.Bands[i])-math.Sqrt(b.Bands[i]), 2)
	}
	distance := 0.60*math.Sqrt(spectral/2) +
		0.15*math.Abs(a.Brightness-b.Brightness) +
		0.15*math.Abs(math.Sqrt(a.Energy)-math.Sqrt(b.Energy)) +
		0.08*math.Abs(math.Sqrt(a.Dynamics)-math.Sqrt(b.Dynamics)) +
		0.05*math.Abs(a.ZeroCross-b.ZeroCross)
	if a.Tempo > 0 && b.Tempo > 0 {
		distance += 0.16 * min(1, math.Abs(math.Log2(a.Tempo/b.Tempo))) * min(a.Pulse, b.Pulse)
	}
	return math.Exp(-3 * distance)
}

func diverse(candidates []candidate, limit int, strength float64) []Track {
	picked := make([]Track, 0, limit)
	artists, albums := make(map[string]int), make(map[string]int)
	digests := make(map[string]bool)
	for len(candidates) > 0 && len(picked) < limit {
		index, best := -1, math.Inf(-1)
		for i, c := range candidates {
			if c.digest != "" && digests[c.digest] {
				continue
			}
			artist := strings.ToLower(c.Artist)
			album := artist + "\x00" + strings.ToLower(c.Album)
			adjusted := c.score - strength*(0.11*float64(artists[artist])+0.14*float64(albums[album]))
			if adjusted > best || (adjusted == best && index >= 0 && c.ID < candidates[index].ID) {
				index, best = i, adjusted
			}
		}
		if index < 0 {
			break
		}
		chosen := candidates[index]
		artist := strings.ToLower(chosen.Artist)
		if artist != "" {
			artists[artist]++
		}
		if chosen.Album != "" {
			albums[artist+"\x00"+strings.ToLower(chosen.Album)]++
		}
		digests[chosen.digest] = true
		chosen.Track.Reason = chosen.reason + chosen.referenceTitle
		picked = append(picked, chosen.Track)
		candidates = slices.Delete(candidates, index, index+1)
	}
	return picked
}
