package compat

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
	"musicano/internal/discovery"
)

func TestSubsonicBrowsingAndRange(t *testing.T) {
	backend := compatFixture(t)
	root := call(t, backend, 2, "getArtists.view?f=json")
	artists := object(t, root["artists"])
	index := object(t, collectionItems(t, artists["index"], 1)[0])
	artist := object(t, collectionItems(t, index["artist"], 1)[0])
	if artist["name"] != "Ada & Kai" {
		t.Fatalf("artist=%v", artist)
	}
	root = call(t, backend, 2, "getArtist?f=json&id="+url.QueryEscape(artist["id"].(string)))
	albums := collectionItems(t, object(t, root["artist"])["album"], 1)
	album := object(t, albums[0])
	if album["duration"] != 200.0 {
		t.Fatalf("album=%v", album)
	}
	root = call(t, backend, 2, "getAlbum?f=json&id="+url.QueryEscape(album["id"].(string)))
	songs := collectionItems(t, object(t, root["album"])["song"], 2)
	if object(t, songs[0])["title"] != "Aufgang" {
		t.Fatalf("songs=%v", songs)
	}

	root = call(t, backend, 2, "search3?f=json&query=auf&artistCount=0&albumCount=0")
	collectionItems(t, object(t, root["searchResult3"])["song"], 1)

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/rest/stream.view?id=1", nil)
	req.Header.Set("Test-User", "2")
	req.Header.Set("Range", "bytes=2-4")
	backend.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusPartialContent || recorder.Body.String() != "gin" {
		t.Fatalf("Range response=%d %q", recorder.Code, recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/rest/getSong.view?id=1", nil)
	req.Header.Set("Test-User", "2")
	backend.ServeHTTP(recorder, req)
	var response struct {
		XMLName xml.Name
		Status  string `xml:"status,attr"`
		Song    struct {
			Artist string `xml:"artist,attr"`
		} `xml:"song"`
	}
	if err := xml.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.XMLName.Space != "http://subsonic.org/restapi" || response.Status != "ok" || response.Song.Artist != "Ada & Kai" {
		t.Fatalf("XML=%+v", response)
	}

	assertError(t, call(t, backend, 0, "ping?f=json"), 40)
	assertError(t, call(t, backend, 2, "getSong?f=json&id=3"), 70)
	assertError(t, call(t, backend, 2, "startScan?f=json"), 50)
	folders := object(t, call(t, backend, 2, "getMusicFolders?f=json")["musicFolders"])
	if folder := object(t, collectionItems(t, folders["musicFolder"], 1)[0]); folder["id"] != 1.0 {
		t.Fatalf("folder=%v", folder)
	}
	extensions := call(t, backend, 0, "getOpenSubsonicExtensions?f=json")
	collectionItems(t, extensions["openSubsonicExtensions"], 3)
	recorder = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/rest/search3", strings.NewReader("query=abend&f=json&artistCount=0&albumCount=0"))
	req.Header.Set("Test-User", "2")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	backend.ServeHTTP(recorder, req)
	if !strings.Contains(recorder.Body.String(), "Abend") || strings.Contains(recorder.Body.String(), "Aufgang") {
		t.Fatalf("form POST=%s", recorder.Body)
	}
}

func TestSharedPlaylistsQueueAndFeedback(t *testing.T) {
	backend := compatFixture(t)
	ctx := t.Context()
	created := call(t, backend, 2, "createPlaylist?f=json&name=Evening&songId=1&songId=2&songId=1")
	p := object(t, created["playlist"])
	id := p["id"].(string)
	collectionItems(t, p["entry"], 3)
	call(t, backend, 2, "updatePlaylist?f=json&playlistId="+id+"&songIndexToRemove=1&songIdToAdd=2&comment=A+mix")
	updated := call(t, backend, 2, "getPlaylist?f=json&id="+id)
	p = object(t, updated["playlist"])
	if p["comment"] != "A mix" {
		t.Fatalf("playlist=%v", p)
	}
	tracks := collectionItems(t, p["entry"], 3)
	for i, want := range []string{"1", "1", "2"} {
		if object(t, tracks[i])["id"] != want {
			t.Fatalf("tracks=%v", tracks)
		}
	}
	assertError(t, call(t, backend, 1, "deletePlaylist?f=json&id="+id), 70)
	assertError(t, call(t, backend, 2, "updatePlaylist?f=json&playlistId="+id+"&songIndexToRemove=9"), 10)
	var version int64
	if err := backend.DB.QueryRowContext(ctx, "SELECT version FROM playlists").Scan(&version); err != nil || version != 2 {
		t.Fatalf("playlist rollback/version=%d %v", version, err)
	}
	call(t, backend, 2, "star?f=json&id=1")
	call(t, backend, 2, "setRating?f=json&id=1&rating=5")
	call(t, backend, 2, "scrobble?f=json&id=1")
	if err := backend.DB.QueryRowContext(ctx, "SELECT count(*) FROM track_favourites WHERE user_id=2 AND track_id=1").Scan(&version); err != nil || version != 1 {
		t.Fatalf("shared favorites=%d %v", version, err)
	}
	starred := call(t, backend, 2, "getStarred2?f=json")
	collectionItems(t, object(t, starred["starred2"])["song"], 1)
	starred = call(t, backend, 2, "getStarred2?f=json&musicFolderId=2")
	collectionItems(t, object(t, starred["starred2"])["song"], 0)
	details := object(t, call(t, backend, 2, "getSong?f=json&id=1")["song"])
	if details["userRating"] != 5.0 || details["playCount"] != 1.0 || details["starred"] == nil {
		t.Fatalf("track annotations=%v", details)
	}

	call(t, backend, 2, "savePlayQueue?f=json&id=1&id=2&current=2&position=123&c=AudioClient")
	rest := call(t, backend, 2, "getPlayQueue?f=json")
	queue := object(t, rest["playQueue"])
	if queue["current"] != "2" || queue["position"] != 123.0 || queue["changedBy"] != "AudioClient" || queue["changed"] == nil {
		t.Fatalf("queue=%v", queue)
	}
	if _, err := backend.DB.ExecContext(ctx, `UPDATE queues SET current_index=-1, version=version+1`); err != nil {
		t.Fatal(err)
	}
	queue = object(t, call(t, backend, 2, "getPlayQueue?f=json")["playQueue"])
	if queue["current"] != "1" || queue["position"] != 0.0 || queue["changedBy"] != "Musicano" {
		t.Fatalf("queue fallback=%v", queue)
	}
}

func TestSonicAndSynchronizedLyrics(t *testing.T) {
	backend := compatFixture(t)
	root := call(t, backend, 2, "getSonicSimilarTracks?f=json&id=1")
	matches := collectionItems(t, root["sonicMatch"], 1)
	if object(t, object(t, matches[0])["entry"])["id"] != "2" {
		t.Fatalf("matches=%v", matches)
	}
	root = call(t, backend, 2, "findSonicPath?f=json&startSongId=1&endSongId=2")
	matches = collectionItems(t, root["sonicMatch"], 2)
	if object(t, object(t, matches[0])["entry"])["id"] != "1" || object(t, object(t, matches[1])["entry"])["id"] != "2" {
		t.Fatalf("path=%v", matches)
	}
	root = call(t, backend, 2, "getLyricsBySongId?f=json&id=1")
	full := collectionItems(t, object(t, root["lyricsList"])["structuredLyrics"], 1)
	structured := object(t, full[0])
	if structured["synced"] != true || structured["offset"] != -50.0 {
		t.Fatalf("lyrics=%v", structured)
	}
	line := object(t, collectionItems(t, structured["line"], 3)[0])
	if line["start"] != 1300.0 || line["value"] != "First <verse>" {
		t.Fatalf("line=%v", line)
	}
}

func TestAdminAssetsServedWithPolicy(t *testing.T) {
	admin := Admin()
	for _, path := range []string{"/admin/", "/admin/admin.css", "/admin/admin.js"} {
		w := httptest.NewRecorder()
		admin.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 200 || w.Header().Get("Content-Security-Policy") == "" || w.Body.Len() == 0 {
			t.Fatalf("%s: %d %q", path, w.Code, w.Header())
		}
	}
}

func call(t *testing.T, b Backend, user int64, suffix string) map[string]any {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/rest/"+suffix, nil)
	r.Header.Set("Test-User", strconv.FormatInt(user, 10))
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	var response map[string]map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("%s: %s: %v", suffix, w.Body.String(), err)
	}
	root := response["subsonic-response"]
	if root == nil {
		t.Fatalf("%s: missing envelope", suffix)
	}
	if root["status"] == "failed" && user > 0 && (strings.HasPrefix(suffix, "getArtists") || strings.HasPrefix(suffix, "createPlaylist")) {
		t.Fatalf("%s: %v", suffix, root["error"])
	}
	return root
}

func assertError(t *testing.T, r map[string]any, code int) {
	t.Helper()
	if r["status"] != "failed" || object(t, r["error"])["code"] != float64(code) {
		t.Fatalf("wanted error %d, got %v", code, r)
	}
}

func object(t *testing.T, value any) map[string]any {
	t.Helper()
	out, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("wanted object, got %v", value)
	}
	return out
}

func collectionItems(t *testing.T, value any, length int) []any {
	t.Helper()
	out, ok := value.([]any)
	if !ok || len(out) != length {
		t.Fatalf("wanted array of length %d, got %v", length, value)
	}
	return out
}

func compatFixture(t *testing.T) Backend {
	t.Helper()
	ctx := t.Context()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	schema, err := os.ReadFile("../musicano/schema.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys=ON;"+string(schema)); err != nil {
		t.Fatal(err)
	}
	if err := discovery.New(db, nil, "").Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	b := Backend{DB: db}
	if err := b.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO users(id,username,password,role) VALUES(1,'root','test','admin'),(2,'reader','test','user');
INSERT INTO libraries(id,name,root) VALUES(1,'Shared','shared'),(2,'Private','private');
INSERT INTO library_permissions(user_id,library_id,can_write) VALUES(2,1,0);
INSERT INTO tracks(id,library_id,path,title,artist,album,album_artist,genre,format,
	track_no,disc,year,size,mtime,digest,file_digest,available,seen,created_at,duration_ms,sample_rate,bit_depth,bitrate,artwork,lyrics) VALUES
	(1,1,'First.flac','Aufgang','Ada & Kai','Aurora','Ada & Kai','Ambient','flac',1,1,2025,8,1,'one','one',1,'scan',1,100000,44100,24,250000,0,''),
	(2,1,'Second.flac','Abend','Ada & Kai','Aurora','Ada & Kai','Ambient','flac',2,1,2025,8,1,'two','two',1,'scan',1,100000,44100,24,250000,0,''),
	(3,2,'Hidden.flac','Private','Private','Private','Private','Ambient','flac',1,1,2025,8,1,'three','three',1,'scan',1,100000,44100,24,250000,0,'');
INSERT INTO audio_analysis(digest,model,state,vector,updated_at) VALUES
	('one','test','ready','{"bands":[1,0,0,0,0,0,0,0],"energy":0.1}',1),
	('two','test','ready','{"bands":[0.5,0.5,0,0,0,0,0,0],"energy":0.2}',1),
	('three','test','ready','{"bands":[1,0,0,0,0,0,0,0],"energy":0.1}',1);`); err != nil {
		t.Fatal(err)
	}
	input := []Track{
		{ID: 1, LibraryID: 1, Path: "First.flac", Title: "Aufgang", Artist: "Ada & Kai", Album: "Aurora", Genre: "Ambient", DurationMS: 100000, TrackNo: 1, Year: 2025},
		{ID: 2, LibraryID: 1, Path: "Second.flac", Title: "Abend", Artist: "Ada & Kai", Album: "Aurora", Genre: "Ambient", DurationMS: 100000, TrackNo: 2, Year: 2025},
		{ID: 3, LibraryID: 2, Path: "Hidden.flac", Title: "Private", Artist: "Private", Album: "Private", Genre: "Ambient", DurationMS: 100000, TrackNo: 1, Year: 2025},
	}
	b.Authenticate = func(r *http.Request) (int64, bool) {
		id, _ := strconv.ParseInt(r.Header.Get("Test-User"), 10, 64)
		return id, id == 1
	}
	b.Tracks = func(_ context.Context, user int64, query string, limit, offset int) ([]Track, error) {
		var tracks []Track
		for _, track := range input {
			if (user == 1 || track.LibraryID == 1) && strings.Contains(strings.ToLower(track.Title+" "+track.Artist+" "+track.Album), strings.ToLower(query)) {
				tracks = append(tracks, track)
			}
		}
		return section(tracks, offset, limit), nil
	}
	b.WalkTracks = func(ctx context.Context, user int64, query string, visit func(Track) bool) error {
		visible, err := b.Tracks(ctx, user, query, len(input), 0)
		if err != nil {
			return err
		}
		for _, track := range visible {
			if !visit(track) {
				break
			}
		}
		return nil
	}
	b.Find = func(_ context.Context, user, id int64) (Track, error) {
		for _, track := range input {
			if track.ID == id && (user == 1 || track.LibraryID == 1) {
				return track, nil
			}
		}
		return Track{}, sql.ErrNoRows
	}
	b.Stream = func(w http.ResponseWriter, r *http.Request, _, _ int64, _ bool) {
		http.ServeContent(w, r, "First.flac", time.Time{}, bytes.NewReader([]byte("Ogging!")))
	}
	b.Libraries = func(_ context.Context, user int64) ([]Library, error) {
		libraries := []Library{{ID: 1, Name: "Shared"}}
		if user == 1 {
			libraries = append(libraries, Library{ID: 2, Name: "Private"})
		}
		return libraries, nil
	}
	b.Lyrics = func(context.Context, int64, int64) (string, error) {
		return "[offset:-50]\n[00:01.3][00:04.00]First <verse>\n[00:02.010]Second verse", nil
	}
	return b
}
