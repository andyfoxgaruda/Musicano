package musicano

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const testSetupKey = "test-setup-key-123456"
const testPassword = "strong-test-password"

func fixture(t *testing.T, probe string) (*App, http.Handler, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	dir := t.TempDir()
	root := filepath.Join(dir, "library")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	app, err := Open(ctx, Config{Data: filepath.Join(dir, "data"), Name: "Test", Roots: []string{root}, SetupKey: testSetupKey, Writable: true, WebDAV: true, LegacyAuth: true, FFprobe: probe}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); app.Close() })
	handler, err := app.Handler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return app, handler, root
}

func request(h http.Handler, method, path, body, access string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if access != "" {
		r.Header.Set("Authorization", "Bearer "+access)
	}
	for i := 0; i < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func requireStatus(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d, response %s", w.Code, status, w.Body.String())
	}
}

func loginFixture(t *testing.T, h http.Handler) tokens {
	t.Helper()
	w := request(h, "POST", "/api/v1/auth/setup", fmt.Sprintf(`{"username":"admin","password":%q,"setup_key":%q}`, testPassword, testSetupKey), "")
	requireStatus(t, w, 201)
	w = request(h, "POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":"admin","password":%q}`, testPassword), "")
	requireStatus(t, w, 200)
	return tokenResponse(t, w)
}

func tokenResponse(t *testing.T, w *httptest.ResponseRecorder) tokens {
	t.Helper()
	var result tokens
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.AccessToken) != 64 || len(result.RefreshToken) != 64 {
		t.Fatal("missing tokens")
	}
	return result
}

func TestAuthenticationRotationAndLibraryPermissions(t *testing.T) {
	a, h, root := fixture(t, "")
	session := loginFixture(t, h)
	requireStatus(t, request(h, "POST", "/api/v1/auth/setup", fmt.Sprintf(`{"username":"admin","password":%q,"setup_key":%q}`, testPassword, testSetupKey), ""), 409)
	w := request(h, "POST", "/api/v1/auth/refresh", fmt.Sprintf(`{"refresh_token":%q}`, session.RefreshToken), "")
	requireStatus(t, w, 200)
	requireStatus(t, request(h, "GET", "/api/v1/auth/me", "", session.AccessToken), 401)
	requireStatus(t, request(h, "POST", "/api/v1/auth/refresh", fmt.Sprintf(`{"refresh_token":%q}`, session.RefreshToken), ""), 401)
	admin := tokenResponse(t, w).AccessToken
	if err := os.WriteFile(filepath.Join(root, "sample.wav"), syntheticWAV(), 0600); err != nil {
		t.Fatal(err)
	}
	a.scanOnce(t.Context())
	w = request(h, "POST", "/api/v1/admin/users", fmt.Sprintf(`{"username":"listener","password":%q}`, testPassword), admin)
	requireStatus(t, w, 201)
	w = request(h, "POST", "/api/v1/auth/login", fmt.Sprintf(`{"username":"listener","password":%q}`, testPassword), "")
	requireStatus(t, w, 200)
	listener := tokenResponse(t, w).AccessToken
	requireStatus(t, request(h, "GET", "/api/v1/tracks/1/stream", "", listener), 404)
	requireStatus(t, request(h, "GET", "/api/v1/admin/users", "", listener), 403)
	requireStatus(t, request(h, "GET", "/api/v1/admin/logs", "", listener), 403)
	requireStatus(t, request(h, "PUT", "/api/v1/admin/users/2/libraries/1", `{"read":true,"write":false}`, admin), 204)
	requireStatus(t, request(h, "GET", "/api/v1/tracks/1/stream", "", listener), 200)
	requireStatus(t, request(h, "DELETE", "/api/v1/files/1", "", listener, "X-Musicano-Confirm", "trash"), 403)
	requireStatus(t, request(h, "POST", "/api/v1/auth/logout", "", admin), 204)
	requireStatus(t, request(h, "GET", "/api/v1/auth/me", "", admin), 401)
}

func syntheticWAV() []byte {
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+1600))
	b.WriteString("WAVEfmt ")
	for _, n := range []any{uint32(16), uint16(1), uint16(1), uint32(8000), uint32(16000), uint16(2), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, n)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(1600))
	for i := range 800 {
		binary.Write(&b, binary.LittleEndian, int16(i%127*100))
	}
	return b.Bytes()
}

func TestCatalogueRangesFileOperationsAndState(t *testing.T) {
	a, h, root := fixture(t, os.Getenv("MUSICANO_TEST_FFPROBE"))
	access := loginFixture(t, h).AccessToken
	audio := syntheticWAV()
	if err := os.Mkdir(filepath.Join(root, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(h, "POST", "/api/v1/files/upload?library_id=1&path=original.wav", string(audio), access), 201)
	requireStatus(t, request(h, "POST", "/api/v1/files/upload?library_id=1&path=original.wav", string(audio), access), 409)
	requireStatus(t, request(h, "POST", "/api/v1/files/upload?library_id=1&path=..%2Foutside.wav", string(audio), access), 400)
	a.scanOnce(t.Context())
	w := request(h, "GET", "/api/v1/tracks/1/stream", "", access, "Range", "bytes=5-29")
	requireStatus(t, w, 206)
	if !bytes.Equal(w.Body.Bytes(), audio[5:30]) || w.Header().Get("Content-Type") != "audio/wav" {
		t.Fatal("range response changed audio or format")
	}
	w = request(h, "GET", "/api/v1/tracks/1/download", "", access)
	requireStatus(t, w, 200)
	if !bytes.Equal(w.Body.Bytes(), audio) {
		t.Fatal("download changed original bytes")
	}
	requireStatus(t, request(h, "HEAD", "/api/v1/tracks/1/stream", "", access), 200)
	if os.Getenv("MUSICANO_TEST_FFPROBE") != "" {
		item, err := a.findTrack(t.Context(), 1, 1)
		if err != nil || item.SampleRate != 8000 || item.BitDepth != 16 {
			t.Fatalf("unexpected probed WAV metadata: %+v %v", item, err)
		}
	}
	requireStatus(t, request(h, "POST", "/api/v1/playlists", `{"name":"My mix"}`, access), 201)
	requireStatus(t, request(h, "PATCH", "/api/v1/playlists/1", `{"version":1,"track_ids":[1]}`, access), 200)
	requireStatus(t, request(h, "PATCH", "/api/v1/playlists/1", `{"version":1,"name":"Stale"}`, access), 409)
	requireStatus(t, request(h, "PATCH", "/api/v1/playlists/1", `{"version":2,"append_track_id":1}`, access), 200)
	requireStatus(t, request(h, "PATCH", "/api/v1/playlists/1", `{"version":2,"append_track_id":1}`, access), 409)
	w = request(h, "GET", "/api/v1/playlists/1", "", access)
	requireStatus(t, w, 200)
	if strings.Count(w.Body.String(), `"track_id":1`) != 2 {
		t.Fatal("appending replaced existing playlist items or accepted a stale update")
	}
	requireStatus(t, request(h, "PUT", "/api/v1/queue", `{"version":0,"track_ids":[1],"index":0,"position_ms":42}`, access), 200)
	requireStatus(t, request(h, "PUT", "/api/v1/queue", `{"version":0,"track_ids":[],"index":-1}`, access), 409)
	requireStatus(t, request(h, "PATCH", "/api/v1/files/1/rename", `{"name":"renamed.wav"}`, access), 204)
	requireStatus(t, request(h, "POST", "/api/v1/files/1/move", `{"path":"folder/moved.wav"}`, access), 204)
	for _, test := range []struct {
		query      string
		wantsTrack bool
	}{
		{"library_id=1&parent=folder", true},
		{"library_id=1&parent=", false},
		{"library_id=999&parent=folder", false},
	} {
		w := request(h, "GET", "/api/v1/tracks?"+test.query, "", access)
		requireStatus(t, w, 200)
		if strings.Contains(w.Body.String(), `"path":"folder/moved.wav"`) != test.wantsTrack {
			t.Fatalf("folder filter %s returned %s", test.query, w.Body.String())
		}
	}
	requireStatus(t, request(h, "GET", "/api/v1/tracks?parent=folder", "", access), 400)
	requireStatus(t, request(h, "DELETE", "/api/v1/files/1", "", access), 400)
	w = request(h, "DELETE", "/api/v1/files/1", "", access, "X-Musicano-Confirm", "trash")
	requireStatus(t, w, 200)
	var result struct{ ID string }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.ID == "" {
		t.Fatal("missing trash ID")
	}
	requireStatus(t, request(h, "GET", "/api/v1/tracks/1/stream", "", access), 404)
	requireStatus(t, request(h, "POST", "/api/v1/trash/"+result.ID+"/restore", "", access), 204)
	if err := os.Rename(filepath.Join(root, "folder", "moved.wav"), filepath.Join(root, "external-move.wav")); err != nil {
		t.Fatal(err)
	}
	a.scanOnce(t.Context())
	w = request(h, "GET", "/api/v1/tracks/1", "", access)
	requireStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), "external-move.wav") {
		t.Fatalf("original track ID did not survive move: %s", w.Body.String())
	}
	w = request(h, "GET", "/api/v1/playlists/1", "", access)
	requireStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"track_id":1`) {
		t.Fatal("playlist lost track through move and restore")
	}
	requireStatus(t, request(h, "POST", "/api/v1/admin/backup", "", access), 201)
	w = request(h, "GET", "/api/v1/admin/logs?limit=1", "", access)
	requireStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"action":"file.restore"`) {
		t.Fatal("audit feed did not contain the latest file action")
	}
}

func TestDAVAndSubsonic(t *testing.T) {
	a, h, root := fixture(t, "")
	loginFixture(t, h)
	if err := os.WriteFile(filepath.Join(root, "tone.wav"), syntheticWAV(), 0600); err != nil {
		t.Fatal(err)
	}
	a.scanOnce(t.Context())
	dav := func(method, path, body string, headers ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.SetBasicAuth("admin", testPassword)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	requireStatus(t, request(h, "GET", "/dav/library/tone.wav", "", ""), 401)
	w := dav("PROPFIND", "/dav/", "", "Depth", "1")
	requireStatus(t, w, 207)
	if !strings.Contains(w.Body.String(), "library") {
		t.Fatalf("library not present in %s", w.Body.String())
	}
	requireStatus(t, dav("GET", "/dav/library/tone.wav", "", "Range", "bytes=0-3"), 206)
	requireStatus(t, dav("MOVE", "/dav/library/tone.wav", "", "Destination", "/dav/library/dav.wav"), 204)
	requireStatus(t, dav("DELETE", "/dav/library/dav.wav", ""), 200)
	requireStatus(t, dav("GET", "/dav/library/dav.wav", ""), 404)
	requireStatus(t, dav("PUT", "/dav/library/tone.wav", string(syntheticWAV())), 201)
	a.scanOnce(t.Context())
	w = request(h, "GET", "/rest/ping.view?u=admin&p="+testPassword+"&v=1.16.1&c=test&f=json", "", "")
	requireStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("Subsonic login returned %s", w.Body.String())
	}
}

func TestFLACRewritePreservesStoredFramesAndPrivateTags(t *testing.T) {
	frames := []byte("synthetic frame payload")
	oldTags, err := updateTags([]flacBlock{{0, make([]byte, 34)}}, map[string]string{"title": "Old"})
	if err != nil {
		t.Fatal(err)
	}
	blocks := append(oldTags, flacBlock{2, []byte("unrelated application data")})
	var original bytes.Buffer
	if err = writeFLAC(&original, bytes.NewReader(frames), blocks); err != nil {
		t.Fatal(err)
	}
	before, err := flacDigest(t.Context(), bytes.NewReader(original.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	src := bytes.NewReader(original.Bytes())
	edited, err := readFLACMetadata(src)
	if err != nil {
		t.Fatal(err)
	}
	edited, err = updateTags(edited, map[string]string{"title": "New title"})
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err = writeFLAC(&output, src, edited); err != nil {
		t.Fatal(err)
	}
	after, err := flacDigest(t.Context(), bytes.NewReader(output.Bytes()))
	if err != nil || before != after {
		t.Fatal("metadata edit changed analysis identity")
	}
	r := bytes.NewReader(output.Bytes())
	meta, err := readFLACMetadata(r)
	if err != nil || !bytes.Contains(meta[1].data, []byte("TITLE=New title")) || !bytes.Equal(meta[2].data, blocks[2].data) {
		t.Fatal("expected updated tags and preserved application data")
	}
	actual, _ := io.ReadAll(r)
	if !bytes.Equal(actual, frames) {
		t.Fatal("frame bytes changed")
	}
}

func TestSymlinkCannotEscapeLibrary(t *testing.T) {
	_, h, root := fixture(t, "")
	access := loginFixture(t, h).AccessToken
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("symlink creation unavailable: " + err.Error())
	}
	w := request(h, "POST", "/api/v1/files/upload?library_id=1&path=link%2Ftest.wav", string(syntheticWAV()), access)
	requireStatus(t, w, 403)
	if _, err := os.Stat(filepath.Join(outside, "test.wav")); !os.IsNotExist(err) {
		t.Fatal("upload escaped into symlink")
	}
}

func TestActualFLACEditKeepsDecodedAudio(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg is unavailable")
	}
	a, h, root := fixture(t, "")
	access := loginFixture(t, h).AccessToken
	name := filepath.Join(root, "recording.flac")
	cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "wav", "-i", "pipe:0", "-metadata", "TITLE=Before", "-c:a", "flac", name)
	cmd.Stdin = bytes.NewReader(syntheticWAV())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create FLAC: %v %s", err, out)
	}
	a.scanOnce(t.Context())
	var digestBefore string
	if err = a.db.QueryRow("SELECT digest FROM tracks WHERE id=1").Scan(&digestBefore); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	decodePCM := func(data []byte) []byte {
		cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-i", "pipe:0", "-f", "s16le", "-c:a", "pcm_s16le", "pipe:1")
		cmd.Stdin = bytes.NewReader(data)
		output, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return output
	}
	w := request(h, "PATCH", "/api/v1/tracks/1/metadata", `{"title":"After","albumartist":"合奏"}`, access)
	requireStatus(t, w, 204)
	a.scanOnce(t.Context())
	updated, err := a.findTrack(t.Context(), 1, 1)
	if err != nil || updated.Title != "After" || updated.AlbumArtist != "合奏" || updated.BitDepth != 16 || updated.SampleRate != 8000 {
		t.Fatalf("unexpected FLAC metadata %+v, error %v", updated, err)
	}
	var digestAfter string
	if err = a.db.QueryRow("SELECT digest FROM tracks WHERE id=1").Scan(&digestAfter); err != nil {
		t.Fatal(err)
	}
	modified, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	if digestBefore != digestAfter || !bytes.Equal(decodePCM(original), decodePCM(modified)) {
		t.Fatal("metadata edit changed decoded audio or analysis identity")
	}
}

func TestInterruptedTrashRecovery(t *testing.T) {
	a, _, root := fixture(t, "")
	if err := os.WriteFile(filepath.Join(root, "source.wav"), syntheticWAV(), 0600); err != nil {
		t.Fatal(err)
	}
	a.scanOnce(t.Context())
	lib := a.libraries[1]
	if err := preparePrivate(lib.root); err != nil {
		t.Fatal(err)
	}
	item := trashRecord{"recovery", 1, 1, "source.wav", ".musicano/trash-recovery", "pending"}
	if _, err := a.db.Exec("INSERT INTO trash VALUES(?,?,?,?,?,0,'pending')", item.key, item.track, item.library, item.original, item.stored); err != nil {
		t.Fatal(err)
	}
	if err := moveNoReplace(lib.root, item.original, filepath.FromSlash(item.stored)); err != nil {
		t.Fatal(err)
	}
	a.recoverTrash(t.Context())
	var state string
	if err := a.db.QueryRow("SELECT state FROM trash WHERE id=?", item.key).Scan(&state); err != nil || state != "ready" {
		t.Fatalf("state %s: %v", state, err)
	}
	if _, err := a.db.Exec("UPDATE trash SET state='restoring' WHERE id=?", item.key); err != nil {
		t.Fatal(err)
	}
	if err := lib.root.Link(filepath.FromSlash(item.stored), item.original); err != nil {
		t.Fatal(err)
	}
	a.recoverTrash(t.Context())
	if _, err := lib.root.Stat(filepath.FromSlash(item.stored)); !os.IsNotExist(err) {
		t.Fatal("interrupted restore left duplicate link")
	}
	var restoredPath string
	var available bool
	if err := a.db.QueryRow("SELECT path,available FROM tracks WHERE id=1").Scan(&restoredPath, &available); err != nil || !available || restoredPath != item.original {
		t.Fatalf("restored track has path %s, available %v, query error %v", restoredPath, available, err)
	}
}
