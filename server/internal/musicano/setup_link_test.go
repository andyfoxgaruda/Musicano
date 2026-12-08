package musicano

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestGeneratedSetupLink(t *testing.T) {
	ctx := t.Context()
	cfg := Config{Address: "0.0.0.0:4747", Data: filepath.Join(t.TempDir(), "data")}
	app, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if app != nil {
			app.Close()
		}
	}()
	link, err := url.Parse(app.SetupURL())
	if err != nil || link.Host != "127.0.0.1:4747" || link.Path != "/admin/" {
		t.Fatal("initial setup did not produce a local link")
	}
	key, found := strings.CutPrefix(link.Fragment, "setup=")
	if !found || len(key) != 64 || link.RawQuery != "" {
		t.Fatal("setup token must be in the URL fragment")
	}
	h, err := app.Handler(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info := request(h, http.MethodGet, "/api/v1/server", "", "")
	if strings.Contains(info.Body.String(), key) {
		t.Fatal("server info exposed the bootstrap token")
	}
	payload := credentials{Username: "admin", Password: testPassword}
	noToken, _ := json.Marshal(payload)
	requireStatus(t, request(h, http.MethodPost, "/api/v1/auth/setup", string(noToken), ""), 403)
	payload.SetupKey = key
	body, _ := json.Marshal(payload)
	requireStatus(t, request(h, http.MethodPost, "/api/v1/auth/setup", string(body), ""), 201)
	requireStatus(t, request(h, http.MethodPost, "/api/v1/auth/setup", string(body), ""), 409)
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	app = nil
	reopened, err := Open(ctx, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if reopened.SetupURL() != "" {
		t.Fatal("setup link must not be generated after initialization")
	}
}
