package musicano

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdminManagedLibrary(t *testing.T) {
	dir := t.TempDir()
	parent := filepath.Join(dir, "music")
	root := filepath.Join(parent, "albums")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tone.wav"), syntheticWAV(), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cfg := Config{Data: filepath.Join(dir, "data"), LibraryParent: parent,
		SetupKey: testSetupKey, PublicURL: "https://music.example.test/music", WebDAV: true}
	app, err := Open(ctx, cfg, nil)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer func() {
		cancel()
		if app != nil {
			app.Close()
		}
	}()
	handler, err := app.Handler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	access := loginFixture(t, handler).AccessToken
	const route = "/api/v1/admin/libraries"
	body := `{"name":"Albums","path":"albums"}`
	requireStatus(t, request(handler, http.MethodPost, route, body, ""), 401)
	requireStatus(t, request(handler, http.MethodPost, route, `{"name":"Outside","path":"../data"}`, access), 400)
	requireStatus(t, request(handler, http.MethodPost, route, body, access), 201)
	requireStatus(t, request(handler, http.MethodPost, route, body, access), 409)
	requireStatus(t, request(handler, http.MethodPatch, route+"/1", `{"name":"Test albums"}`, access), 200)
	requireStatus(t, request(handler, http.MethodPost, route+"/1/scan?mode=verify", "", access), 202)
	requireStatus(t, request(handler, http.MethodPost, route+"/2/scan", "", access), 404)
	deadline := time.Now().Add(5 * time.Second)
	for {
		w := request(handler, http.MethodGet, "/api/v1/tracks?library_id=1", "", access)
		requireStatus(t, w, 200)
		if strings.Contains(w.Body.String(), "tone.wav") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("library scan did not index the generated track")
		}
		time.Sleep(20 * time.Millisecond)
	}
	w := request(handler, http.MethodGet, "/api/v1/admin/connections", "", access)
	requireStatus(t, w, 200)
	if !strings.Contains(w.Body.String(), cfg.PublicURL) {
		t.Fatal("configured HTTPS URL missing from connection settings")
	}
	cancel()
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app = nil
	reopened, err := Open(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	expected, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if lib, ok := reopened.lookupLibrary(1); !ok || lib.Name != "Test albums" || filepath.Clean(lib.root.Name()) != expected {
		t.Fatal("library root, name, or identity did not persist")
	}
}
