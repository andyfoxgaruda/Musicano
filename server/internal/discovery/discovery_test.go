package discovery

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func testTone(t *testing.T, hz float64) Features {
	t.Helper()
	samples := make([]byte, 2*analysisRate)
	for i := 0; i < analysisRate; i++ {
		value := int16(10000 * math.Sin(2*math.Pi*hz*float64(i)/analysisRate))
		binary.LittleEndian.PutUint16(samples[2*i:], uint16(value))
	}
	f, err := measurePCM(bytes.NewReader(samples))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAudioFeaturesSeparateFrequencies(t *testing.T) {
	low, nearby, high := testTone(t, 200), testTone(t, 210), testTone(t, 2400)
	if low.Bands[2] < 0.95 || high.Bands[5] < 0.95 || high.Brightness <= low.Brightness {
		t.Fatalf("unexpected spectral distributions: low %v high %v", low, high)
	}
	if sonicSimilarity(&low, &nearby) <= sonicSimilarity(&low, &high)+0.5 {
		t.Fatal("close frequencies should sound closer than widely spaced ones")
	}
	if _, err := measurePCM(strings.NewReader("truncated")); err == nil {
		t.Fatal("truncated PCM succeeded")
	}
}

func TestFFmpegAnalysisQueueReusesContent(t *testing.T) {
	binaryPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is required to test the real decoder")
	}
	s := openFixture(t)
	ctx := t.Context()
	if _, err := s.db.ExecContext(ctx, `UPDATE tracks SET digest='one' WHERE id=2;
UPDATE tracks SET available=0 WHERE id=3;`); err != nil {
		t.Fatal(err)
	}
	var wav bytes.Buffer
	for _, field := range []any{
		[4]byte{'R', 'I', 'F', 'F'}, uint32(36 + analysisRate*2), [4]byte{'W', 'A', 'V', 'E'},
		[4]byte{'f', 'm', 't', ' '}, uint32(16), uint16(1), uint16(1), uint32(analysisRate), uint32(analysisRate * 2), uint16(2), uint16(16),
		[4]byte{'d', 'a', 't', 'a'}, uint32(analysisRate * 2),
	} {
		if err := binary.Write(&wav, binary.LittleEndian, field); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < analysisRate; i++ {
		value := int16(10000 * math.Sin(2*math.Pi*300*float64(i)/analysisRate))
		if err := binary.Write(&wav, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	var opens int
	s.ffmpeg = binaryPath
	s.open = func(context.Context, int64) (io.ReadCloser, error) {
		opens++
		return io.NopCloser(bytes.NewReader(wav.Bytes())), nil
	}
	for range 3 {
		if _, err := s.analyzeNext(ctx); err != nil {
			t.Fatal(err)
		}
	}
	var state string
	if err := s.db.QueryRowContext(ctx, `SELECT state FROM audio_analysis WHERE digest='one'`).Scan(&state); err != nil {
		t.Fatal(err)
	}
	if opens != 1 || state != "ready" {
		t.Fatalf("got opens=%d and state=%s", opens, state)
	}
}

func TestRankLearnsIndependentExamplesAndAvoidsRepetition(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	options := rankingOptions{novelty: 1, diversity: 1}
	a, b, c := testTone(t, 200), testTone(t, 2400), testTone(t, 6000)
	examples := []example{{Track: Track{Title: "Acoustic"}, features: &a, weight: 1},
		{Track: Track{Title: "Electronic"}, features: &b, weight: 1}}
	candidates := []candidate{
		{Track: Track{ID: 1}, features: &a}, {Track: Track{ID: 2}, features: &b},
		{Track: Track{ID: 3}, features: &c},
		{Track: Track{ID: 4}, features: &a, lastPlay: now.Unix(), plays: 20},
		{Track: Track{ID: 5}, features: &a, lastSkip: now.Unix(), skips: 5},
	}
	for i := range candidates {
		if !rankCandidate(&candidates[i], examples, nil, now, options) {
			t.Fatalf("candidate %d was unexpectedly filtered", i)
		}
	}
	for _, wanted := range candidates[:2] {
		for _, other := range candidates[2:] {
			if wanted.score <= other.score {
				t.Errorf("wanted %+v to rank above %+v", wanted, other)
			}
		}
	}
	if first, second := candidates[0].reason+candidates[0].referenceTitle, candidates[1].reason+candidates[1].referenceTitle; first != "Sounds like Acoustic" || second != "Sounds like Electronic" {
		t.Fatalf("expected distinct explanations, got %q and %q", first, second)
	}
	if rankCandidate(&candidate{negative: 1}, examples, nil, now, options) {
		t.Error("explicit negative feedback should exclude the track")
	}
}

func TestSonicJourneyOnlyIncludesVisibleAnalysedTracks(t *testing.T) {
	s := openFixture(t)
	ctx := t.Context()
	a, b := testTone(t, 200), testTone(t, 2400)
	for digest, features := range map[string]Features{"one": a, "two": b, "three": a} {
		raw, err := json.Marshal(features)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO audio_analysis VALUES(?,?,'ready',?,0)`, digest, modelVersion, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	if steps, err := s.SonicJourney(ctx, 1, 1, 2); err != nil || len(steps) != 2 || steps[0].ID != 1 || steps[1].ID != 2 {
		t.Fatalf("unexpected journey: steps=%v error=%v", steps, err)
	}
	if steps, err := s.SonicJourney(ctx, 1, 1, 3); err == nil {
		t.Fatalf("private track disclosed in journey %v", steps)
	}
}

func BenchmarkDiscoveryScoring(b *testing.B) {
	const catalogue = 10000
	now := time.Unix(1_800_000_000, 0)
	options := rankingOptions{novelty: 1, diversity: 1}
	examples := make([]example, 30)
	for i := range examples {
		feature := Features{Energy: float64(i) / 30}
		feature.Bands[i%len(feature.Bands)] = 1
		examples[i] = example{Track: Track{Title: "Reference"}, features: &feature, weight: 1}
	}
	for b.Loop() {
		for i := range catalogue {
			feature := examples[i%len(examples)].features
			c := candidate{Track: Track{ID: int64(i + 1)}, features: feature}
			rankCandidate(&c, examples, nil, now, options)
		}
	}
}

func openFixture(t *testing.T) *Service {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`PRAGMA foreign_keys=ON;
CREATE TABLE users(id INTEGER PRIMARY KEY, role TEXT NOT NULL);
CREATE TABLE tracks(id INTEGER PRIMARY KEY, library_id INTEGER, title TEXT, artist TEXT, album TEXT, genre TEXT, digest TEXT, available INTEGER,
  format TEXT DEFAULT 'flac', artwork INTEGER DEFAULT 1, duration_ms INTEGER DEFAULT 1000, sample_rate INTEGER DEFAULT 44100,
  bit_depth INTEGER DEFAULT 16, bitrate INTEGER DEFAULT 640000);
CREATE TABLE library_permissions(user_id INTEGER,library_id INTEGER,can_write INTEGER);
CREATE TABLE playlists(id INTEGER PRIMARY KEY,user_id INTEGER,created_at INTEGER);
CREATE TABLE playlist_items(playlist_id INTEGER,track_id INTEGER);
INSERT INTO users VALUES(1,'user'),(2,'admin');
INSERT INTO library_permissions VALUES(1,10,0);
INSERT INTO tracks(id,library_id,title,artist,album,genre,digest,available) VALUES(1,10,'A','Artist','Album','Genre','one',1),(2,10,'B','Artist','Album','Genre','two',1),
  (3,11,'Private','','','','three',1),(4,10,'Missing','','','','four',0);`)
	if err != nil {
		t.Fatal(err)
	}
	s := New(db, nil, "")
	for range 2 {
		if err := s.Migrate(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestPrivateDiscoveryHistoryAndFavouriteRoutes(t *testing.T) {
	s := openFixture(t)
	mux := http.NewServeMux()
	user := func(r *http.Request) (int64, bool) {
		switch r.Header.Get("Test-User") {
		case "user":
			return 1, false
		case "admin":
			return 2, true
		default:
			return 0, false
		}
	}
	visible := func(ctx context.Context, userID, trackID int64) bool {
		var found int64
		return s.db.QueryRowContext(ctx, `SELECT t.id FROM tracks t JOIN users u ON u.id=?
WHERE `+trackScope+` AND t.id=?`, userID, trackID).Scan(&found) == nil
	}
	s.Register(mux, user, visible)
	request := func(method, path, username, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		r.Header.Set("Test-User", username)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s status=%d want=%d response=%s", method, path, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	request("GET", "/recommendations", "", "", 401)
	request("GET", "/analysis/status", "user", "", 403)
	request("GET", "/analysis/status", "admin", "", 200)
	request("GET", "/analysis/jobs", "admin", "", 200)
	request("GET", "/analysis/tracks/1", "admin", "", 200)
	request("POST", "/analysis/pause", "admin", "", 204)
	request("POST", "/analysis/retry?track_id=1", "admin", "", 204)
	request("POST", "/analysis/resume", "admin", "", 204)
	request("POST", "/favourites", "user", `{"track_id":3}`, 404)
	request("POST", "/favourites", "user", `{"track_id":1}`, 204)
	request("PATCH", "/recommendations/settings", "user", `{"diversity":2}`, 204)
	if favorites := request("GET", "/favourites", "user", "", 200); !strings.Contains(favorites, `"title":"A"`) {
		t.Fatal(favorites)
	}
	for range 2 {
		request("POST", "/playback/events", "user", `{"track_id":1,"type":"complete","event_id":"same-event"}`, 204)
	}
	request("POST", "/playback/events", "user", `{"track_id":2,"type":"dislike"}`, 204)
	if stats := request("GET", "/statistics", "user", "", 200); !strings.Contains(stats, `"completions":1`) {
		t.Fatal(stats)
	}
	if history := request("GET", "/history", "admin", "", 200); strings.Contains(history, "complete") {
		t.Fatal(history)
	}
	request("GET", "/recommendations?seed=3", "user", "", 404)
	var result struct{ Tracks []Track }
	if body := request("GET", "/recommendations", "user", "", 200); json.Unmarshal([]byte(body), &result) != nil ||
		len(result.Tracks) != 1 || result.Tracks[0].ID != 1 {
		t.Fatal(body)
	}
	var radio struct{ ID string }
	if body := request("POST", "/radio/start", "user", `{"seed_id":1}`, 201); json.Unmarshal([]byte(body), &radio) != nil || radio.ID == "" {
		t.Fatal(body)
	}
	path := fmt.Sprintf("/radio/%s/next", radio.ID)
	request("POST", path, "admin", "", 404)
	request("POST", path, "user", "", 200)
}
