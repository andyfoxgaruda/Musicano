package musicano

import (
	"context"
	"errors"
	"fmt"
	"musicano/internal/external"
	"net/http"
)

type providerInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
}

type playbackSource struct {
	ID             string `json:"id"`
	TrackID        int64  `json:"track_id"`
	Provider       string `json:"provider"`
	Format         string `json:"format"`
	Lossless       bool   `json:"lossless"`
	StreamURL      string `json:"stream_url"`
	DownloadURL    string `json:"download_url"`
	RequiresBearer bool   `json:"requires_bearer"`
}

type musicProvider interface {
	info() providerInfo
	search(context.Context, int64, string, int, int) ([]track, error)
	resolve(context.Context, int64, int64) (playbackSource, error)
}

type localProvider struct{ app *App }

func (p localProvider) info() providerInfo {
	return providerInfo{"local", "Local library", []string{"search", "library", "direct_stream", "download", "artwork"}}
}
func (p localProvider) search(ctx context.Context, user int64, q string, limit, offset int) ([]track, error) {
	return p.app.listTracks(ctx, user, trackFilters{q: q}, limit, offset)
}
func (p localProvider) resolve(ctx context.Context, user, id int64) (playbackSource, error) {
	t, err := p.app.findTrack(ctx, user, id)
	if err != nil {
		return playbackSource{}, err
	}
	lossless := false
	switch t.Format {
	case "flac", "alac", "wav", "aiff", "aif", "ape", "dsf", "dff":
		lossless = true
	}
	base := fmt.Sprintf("/api/v1/tracks/%d", id)
	return playbackSource{fmt.Sprintf("local:%d", id), id, "local", t.Format, lossless, base + "/stream", base + "/download", true}, nil
}

func (a *App) local() musicProvider { return localProvider{a} }
func (a *App) providers(w http.ResponseWriter, r *http.Request) {
	providers := []providerInfo{a.local().info()}
	if a.musicBrainz.Enabled() {
		providers = append(providers, musicBrainzInfo)
	}
	if a.listenBrainz.Enabled() {
		providers = append(providers, listenBrainzInfo)
	}
	jsonResponse(w, 200, map[string]any{"providers": providers})
}

var musicBrainzInfo = providerInfo{"musicbrainz", "MusicBrainz", []string{"metadata", "search"}}
var listenBrainzInfo = providerInfo{"listenbrainz", "ListenBrainz", []string{"metadata", "similar"}}

func metadataCapabilities(info providerInfo, enabled func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !enabled() {
			jsonError(w, 404, "provider disabled")
			return
		}
		jsonResponse(w, 200, info)
	}
}

func externalFailure(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, external.ErrDisabled):
		jsonError(w, 404, "provider disabled")
	case errors.Is(err, external.ErrInvalid):
		jsonError(w, 400, "invalid provider request")
	case errors.Is(err, external.ErrRateLimited):
		w.Header().Set("Retry-After", "1")
		jsonError(w, 429, "provider rate limit reached")
	default:
		jsonError(w, 502, "external provider unavailable")
	}
}

func (a *App) musicBrainzSearch(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	items, err := a.musicBrainz.Search(r.Context(), r.URL.Query().Get("q"), min(limit, 100), offset)
	if err != nil {
		externalFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"recordings": items})
}

func (a *App) listenBrainzSimilar(w http.ResponseWriter, r *http.Request) {
	limit, _ := page(r)
	items, err := a.listenBrainz.Similar(r.Context(), r.URL.Query().Get("mbid"), min(limit, 100))
	if err != nil {
		externalFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"recordings": items})
}
func (a *App) localCapabilities(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, 200, a.local().info())
}
func (a *App) providerSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	if len(q) > 512 {
		jsonError(w, 400, "search query too long")
		return
	}
	limit, offset := page(r)
	items, err := a.local().search(r.Context(), actor(r).ID, q, limit, offset)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"tracks": items})
}
func (a *App) sources(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	s, err := a.local().resolve(r.Context(), actor(r).ID, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"sources": []playbackSource{s}})
}
func (a *App) resolve(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	a.resolveSource(w, r, id)
}
func (a *App) resolveProvider(w http.ResponseWriter, r *http.Request) {
	var data struct {
		TrackID int64 `json:"track_id"`
	}
	if !decode(w, r, &data) {
		return
	}
	a.resolveSource(w, r, data.TrackID)
}
func (a *App) resolveSource(w http.ResponseWriter, r *http.Request, id int64) {
	s, err := a.local().resolve(r.Context(), actor(r).ID, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, s)
}
