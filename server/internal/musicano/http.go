package musicano

import (
	"context"
	_ "embed"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"musicano/internal/compat"
	"musicano/internal/discovery"
)

const Version = "0.1.0-dev"

//go:embed openapi.yaml
var openAPI []byte

func (a *App) Handler(ctx context.Context) (http.Handler, error) {
	a.recoverTrash(ctx)
	mux := http.NewServeMux()
	private := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, a.authorize(false, h)) }
	admin := func(pattern string, h http.HandlerFunc) { mux.HandleFunc(pattern, a.authorize(true, h)) }
	mux.HandleFunc("GET /healthz", a.health)
	mux.HandleFunc("GET /api/v1/server", a.serverInfo)
	mux.HandleFunc("GET /api/v1/openapi.yaml", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
		_, _ = w.Write(openAPI)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/admin/", http.StatusTemporaryRedirect)
	})
	mux.Handle("/admin/", compat.Admin())
	mux.HandleFunc("POST /api/v1/auth/setup", a.setup)
	mux.HandleFunc("POST /api/v1/auth/login", a.login)
	mux.HandleFunc("POST /api/v1/auth/refresh", a.refresh)
	private("GET /api/v1/auth/me", func(w http.ResponseWriter, r *http.Request) { jsonResponse(w, 200, actor(r)) })
	private("GET /api/v1/auth/sessions", a.sessions)
	private("DELETE /api/v1/auth/sessions/{id}", a.revoke)
	private("POST /api/v1/auth/logout", a.revoke)
	private("GET /api/v1/libraries", a.libraryList)
	private("GET /api/v1/tracks", a.trackList)
	private("GET /api/v1/tracks/{id}", a.trackDetail)
	private("GET /api/v1/search", a.trackList)
	private("GET /api/v1/albums", a.groups("album"))
	private("GET /api/v1/artists", a.groups("artist"))
	private("GET /api/v1/genres", a.groups("genre"))
	private("GET /api/v1/folders", a.folders)
	private("GET /api/v1/lyrics/{id}", a.lyricsRoute)
	private("GET /api/v1/artwork/{id}", a.artworkRoute)
	private("GET /api/v1/tracks/{id}/stream", a.streamRoute(false))
	private("GET /api/v1/tracks/{id}/download", a.streamRoute(true))
	private("GET /api/v1/tracks/{id}/sources", a.sources)
	private("POST /api/v1/tracks/{id}/resolve-playback", a.resolve)
	private("GET /api/v1/providers", a.providers)
	private("GET /api/v1/providers/musicbrainz/capabilities", metadataCapabilities(musicBrainzInfo, a.musicBrainz.Enabled))
	private("GET /api/v1/providers/musicbrainz/search", a.musicBrainzSearch)
	private("GET /api/v1/providers/listenbrainz/capabilities", metadataCapabilities(listenBrainzInfo, a.listenBrainz.Enabled))
	private("GET /api/v1/providers/listenbrainz/similar", a.listenBrainzSimilar)
	private("GET /api/v1/providers/local/capabilities", a.localCapabilities)
	private("GET /api/v1/providers/local/status", a.localCapabilities)
	private("GET /api/v1/providers/local/search", a.providerSearch)
	private("GET /api/v1/providers/local/library", a.providerSearch)
	private("POST /api/v1/providers/local/resolve-playback", a.resolveProvider)
	private("GET /api/v1/queue", a.readQueue)
	private("PUT /api/v1/queue", a.writeQueue)
	private("GET /api/v1/playlists", a.playlistList)
	private("POST /api/v1/playlists", a.newPlaylist)
	private("GET /api/v1/playlists/{id}", a.playlistDetail)
	private("PATCH /api/v1/playlists/{id}", a.changePlaylist)
	private("DELETE /api/v1/playlists/{id}", a.deletePlaylist)
	private("POST /api/v1/files/upload", a.upload)
	private("POST /api/v1/files/directories", a.mkdir)
	private("PATCH /api/v1/files/{id}/rename", a.move(true))
	private("POST /api/v1/files/{id}/move", a.move(false))
	private("DELETE /api/v1/files/{id}", a.trashTrack)
	private("GET /api/v1/trash", a.trashList)
	private("POST /api/v1/trash/{id}/restore", a.restore)
	private("PATCH /api/v1/tracks/{id}/metadata", a.editMetadata)
	private("PUT /api/v1/tracks/{id}/artwork", a.editArtwork)
	private("GET /api/v1/events", a.events)
	admin("GET /api/v1/admin/status", a.adminStatus)
	admin("GET /api/v1/admin/settings", a.adminSettings)
	admin("GET /api/v1/admin/libraries", a.adminLibraries)
	admin("POST /api/v1/admin/libraries", a.adminAddLibrary)
	admin("PATCH /api/v1/admin/libraries/{id}", a.adminRenameLibrary)
	admin("POST /api/v1/admin/libraries/{id}/scan", a.adminScanLibrary)
	admin("GET /api/v1/admin/connections", a.adminConnections)
	admin("GET /api/v1/admin/logs", a.adminLogs)
	admin("GET /api/v1/admin/health", a.health)
	admin("GET /api/v1/admin/diagnostics", a.adminStatus)
	admin("GET /api/v1/admin/users", a.adminUsers)
	admin("POST /api/v1/admin/users", a.adminAddUser)
	admin("DELETE /api/v1/admin/users/{id}", a.adminDeleteUser)
	admin("PUT /api/v1/admin/users/{id}/libraries/{library}", a.permission)
	admin("POST /api/v1/admin/backup", a.backup)
	admin("POST /api/v1/admin/scan", func(w http.ResponseWriter, r *http.Request) { a.requestScan(); w.WriteHeader(202) })
	admin("GET /api/v1/admin/scan/status", func(w http.ResponseWriter, r *http.Request) { jsonResponse(w, 200, a.scanStatus()) })

	recommendations := discovery.New(a.db, a.openTrack, a.cfg.FFmpeg)
	if err := recommendations.Migrate(ctx); err != nil {
		return nil, err
	}
	a.analysisWake = recommendations.Notify
	extra := http.NewServeMux()
	recommendations.Register(extra, access, a.visible)
	mux.Handle("/api/v1/", a.authorize(false, extra.ServeHTTP))
	backend := a.compatibility()
	if err := backend.Migrate(ctx); err != nil {
		return nil, err
	}
	mux.HandleFunc("/rest/", func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 128<<10)
		backend.ServeHTTP(w, r)
	})
	if a.cfg.WebDAV {
		mux.Handle("/dav/", a.dav())
	}

	workers, stop := context.WithCancel(ctx)
	a.stopWorkers = stop
	a.workers.Go(func() { recommendations.Run(workers) })
	a.workers.Go(func() { a.runScanner(workers) })
	if a.cfg.Watch {
		a.workers.Go(func() { a.runWatcher(workers) })
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		mux.ServeHTTP(w, r)
	}), nil
}

func page(r *http.Request) (int, int) {
	q := r.URL.Query()
	limit := intValue(q.Get("limit"))
	if limit <= 0 {
		limit = 100
	}
	return min(limit, 500), min(max(intValue(q.Get("offset")), 0), 1_000_000)
}

func pathID(w http.ResponseWriter, r *http.Request, key string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(key), 10, 64)
	if err != nil || id <= 0 {
		jsonError(w, 400, "invalid identifier")
		return 0, false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, destination any) bool {
	return decodeLimit(w, r, destination, 1<<20)
}

func decodeLimit(w http.ResponseWriter, r *http.Request, destination any, limit int64) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		jsonError(w, 400, "invalid request body")
		return false
	}
	if decoder.Decode(new(any)) != io.EOF {
		jsonError(w, 400, "expected one JSON document")
		return false
	}
	return true
}

func jsonResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func sameSnapshot(a, b fs.FileInfo) bool {
	return a.Mode().IsRegular() && b.Mode().IsRegular() && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (a *App) folders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, _ := strconv.ParseInt(q.Get("library_id"), 10, 64)
	if !a.canLibrary(r.Context(), actor(r).ID, id, false) {
		jsonError(w, 404, "library not found")
		return
	}
	root := a.libraryAt(id).root
	folder := q.Get("path")
	if folder == "" {
		folder = "."
	} else if err := checkPath(root, folder, false); err != nil {
		a.fileError(w, err)
		return
	}
	dir, err := root.Open(filepath.FromSlash(folder))
	if err != nil {
		a.fileError(w, err)
		return
	}
	defer dir.Close()
	items := []string{}
	limit, offset := page(r)
	for len(items) < limit {
		entries, err := dir.ReadDir(128)
		if err != nil && err != io.EOF {
			a.fileError(w, err)
			return
		}
		for _, entry := range entries {
			if !entry.IsDir() || !safeSegment(entry.Name()) {
				continue
			}
			if offset > 0 {
				offset--
				continue
			}
			items = append(items, entry.Name())
			if len(items) == limit {
				break
			}
		}
		if err == io.EOF {
			break
		}
	}
	jsonResponse(w, 200, map[string]any{"directories": items})
}

func (a *App) compatibility() *compat.Backend {
	convert := func(t track) compat.Track {
		return compat.Track{
			ID: t.ID, LibraryID: t.LibraryID, Path: t.Path, Title: t.Title, Artist: t.Artist, Album: t.Album,
			AlbumArtist: t.AlbumArtist, Genre: t.Genre, Format: t.Format, DurationMS: t.DurationMS, Size: t.Size,
			TrackNo: t.TrackNo, Disc: t.Disc, Year: t.Year, CoverArt: t.Artwork, Created: time.Unix(t.created, 0),
			Bitrate: t.Bitrate / 1000, BitDepth: t.BitDepth, SampleRate: t.SampleRate,
		}
	}
	return &compat.Backend{
		DB: a.db, ServerVersion: Version,
		Authenticate: func(r *http.Request) (int64, bool) {
			p, ok := a.legacyPrincipal(r)
			if !ok {
				return 0, false
			}
			return p.ID, p.Role == "admin"
		},
		Tracks: func(ctx context.Context, user int64, query string, limit, offset int) ([]compat.Track, error) {
			items, err := a.listTracks(ctx, user, trackFilters{q: query}, limit, offset)
			out := make([]compat.Track, 0, len(items))
			for _, item := range items {
				out = append(out, convert(item))
			}
			return out, err
		},
		Find: func(ctx context.Context, user, id int64) (compat.Track, error) {
			t, err := a.findTrack(ctx, user, id)
			return convert(t), err
		},
		WalkTracks: func(ctx context.Context, user int64, query string, yield func(compat.Track) bool) error {
			return a.walkTracks(ctx, user, trackFilters{q: query}, -1, 0, func(t track) bool { return yield(convert(t)) })
		},
		Stream: a.stream, Artwork: a.artwork, Lyrics: a.lyrics,
		Libraries: func(ctx context.Context, user int64) ([]compat.Library, error) {
			result := []compat.Library{}
			ids, _ := a.activeLibraries()
			for _, id := range ids {
				if a.canLibrary(ctx, user, id, false) {
					result = append(result, compat.Library{ID: id, Name: a.libraryAt(id).Name})
				}
			}
			return result, nil
		},
		Scan: a.requestScan, ScanStatus: func() any {
			status := a.scanStatus()
			return map[string]any{"scanning": status.Running, "count": status.Scanned}
		},
	}
}
