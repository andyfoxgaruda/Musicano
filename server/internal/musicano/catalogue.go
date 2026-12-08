package musicano

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type track struct {
	ID             int64  `json:"id"`
	LibraryID      int64  `json:"library_id"`
	Path           string `json:"path"`
	Title          string `json:"title"`
	Artist         string `json:"artist"`
	Album          string `json:"album"`
	AlbumArtist    string `json:"album_artist"`
	Genre          string `json:"genre"`
	Format         string `json:"format"`
	TrackNo        int    `json:"track_no"`
	Disc           int    `json:"disc"`
	Year           int    `json:"year"`
	Size           int64  `json:"size"`
	DurationMS     int64  `json:"duration_ms"`
	SampleRate     int    `json:"sample_rate"`
	BitDepth       int    `json:"bit_depth"`
	Bitrate        int    `json:"bitrate"`
	Artwork        bool   `json:"artwork"`
	created, mtime int64
	digest, lyrics string
}

const trackFields = `id,library_id,path,title,artist,album,album_artist,genre,format,
 track_no,disc,year,size,duration_ms,sample_rate,bit_depth,bitrate,artwork,created_at,mtime,file_digest,lyrics`

func scanTrack(row interface{ Scan(...any) error }) (track, error) {
	var t track
	err := row.Scan(&t.ID, &t.LibraryID, &t.Path, &t.Title, &t.Artist, &t.Album, &t.AlbumArtist, &t.Genre, &t.Format,
		&t.TrackNo, &t.Disc, &t.Year, &t.Size, &t.DurationMS, &t.SampleRate, &t.BitDepth, &t.Bitrate, &t.Artwork,
		&t.created, &t.mtime, &t.digest, &t.lyrics)
	return t, err
}

const readable = `(EXISTS(SELECT 1 FROM users WHERE id=? AND role='admin') OR
 EXISTS(SELECT 1 FROM library_permissions WHERE user_id=? AND library_id=tracks.library_id))`

func (a *App) activeLibraries() ([]int64, string) {
	a.libraryMu.RLock()
	defer a.libraryMu.RUnlock()
	ids := make([]int64, 0, len(a.libraries))
	for id := range a.libraries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	if len(parts) == 0 {
		return ids, "(NULL)"
	}
	return ids, "(" + strings.Join(parts, ",") + ")"
}

type trackFilters struct {
	q, album, albumArtist, artist, genre, folder, sort string
	library                                            int64
	parent                                             *string
}

func (a *App) listTracks(ctx context.Context, user int64, filters trackFilters, limit, offset int) ([]track, error) {
	items := []track{}
	err := a.walkTracks(ctx, user, filters, limit, offset, func(t track) bool { items = append(items, t); return true })
	return items, err
}

func (a *App) walkTracks(ctx context.Context, user int64, filters trackFilters, limit, offset int, yield func(track) bool) error {
	_, active := a.activeLibraries()
	query := "SELECT " + trackFields + " FROM tracks WHERE available=1 AND library_id IN " + active + " AND " + readable
	args := []any{user, user}
	for _, term := range strings.Fields(filters.q) {
		query += " AND instr(lower(title||' '||artist||' '||album||' '||album_artist||' '||genre),lower(?))>0"
		args = append(args, term)
	}
	for _, filter := range []struct{ column, value string }{{"album", filters.album}, {"artist", filters.artist}, {"genre", filters.genre}, {"(CASE WHEN album_artist='' THEN artist ELSE album_artist END)", filters.albumArtist}} {
		if filter.value == "" {
			continue
		}
		query += " AND " + filter.column + "=? COLLATE NOCASE"
		args = append(args, filter.value)
	}
	if filters.folder != "" {
		query += " AND substr(path,1,length(?)+1)=?||'/'"
		args = append(args, filters.folder, filters.folder)
	}
	if filters.library != 0 {
		query += " AND library_id=?"
		args = append(args, filters.library)
	}
	if filters.parent != nil {
		if *filters.parent == "" {
			query += " AND instr(path,'/')=0"
		} else {
			query += " AND substr(path,1,length(?)+1)=?||'/' AND instr(substr(path,length(?)+2),'/')=0"
			args = append(args, *filters.parent, *filters.parent, *filters.parent)
		}
	}
	switch filters.sort {
	case "recent":
		query += " ORDER BY created_at DESC,id DESC"
	case "album":
		query += " ORDER BY album COLLATE NOCASE,disc,track_no,title COLLATE NOCASE,id"
	case "artist":
		query += " ORDER BY artist COLLATE NOCASE,title COLLATE NOCASE,id"
	default:
		query += " ORDER BY title COLLATE NOCASE,id"
	}
	query += " LIMIT ? OFFSET ?"
	args = append(args, limit, offset)
	rows, err := a.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		t, err := scanTrack(rows)
		if err != nil {
			return err
		}
		if !yield(t) {
			break
		}
	}
	return rows.Err()
}

func (a *App) findTrack(ctx context.Context, user, id int64) (track, error) {
	t, err := scanTrack(a.db.QueryRowContext(ctx, "SELECT "+trackFields+" FROM tracks WHERE id=? AND available=1 AND "+readable, id, user, user))
	if err != nil {
		return track{}, err
	}
	if _, ok := a.lookupLibrary(t.LibraryID); !ok {
		return track{}, sql.ErrNoRows
	}
	return t, nil
}

func (a *App) visible(ctx context.Context, user, id int64) bool {
	_, err := a.findTrack(ctx, user, id)
	return err == nil
}

func (a *App) trackList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if len(q.Get("q")) > 512 {
		jsonError(w, 400, "search query too long")
		return
	}
	limit, offset := page(r)
	filters := trackFilters{
		q: q.Get("q"), album: q.Get("album"), albumArtist: q.Get("album_artist"),
		artist: q.Get("artist"), genre: q.Get("genre"), folder: q.Get("folder"), sort: q.Get("sort"),
	}
	if q.Has("library_id") {
		library, err := strconv.ParseInt(q.Get("library_id"), 10, 64)
		if err != nil || library <= 0 {
			jsonError(w, 400, "invalid library id")
			return
		}
		filters.library = library
	}
	if q.Has("parent") {
		parent := q.Get("parent")
		if filters.library == 0 || (parent != "" && !safePath(parent)) {
			jsonError(w, 400, "invalid parent folder")
			return
		}
		filters.parent = &parent
	}
	items, err := a.listTracks(r.Context(), actor(r).ID, filters, limit, offset)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"tracks": items})
}

func (a *App) trackDetail(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	t, err := a.findTrack(r.Context(), actor(r).ID, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, t)
}

func (a *App) groups(group string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p := actor(r)
		limit, offset := page(r)
		groupArtist := "''"
		if group == "album" {
			groupArtist = "CASE WHEN album_artist='' THEN artist ELSE album_artist END"
		}
		_, active := a.activeLibraries()
		query := "SELECT " + group + "," + groupArtist + ",COUNT(*),MIN(CASE WHEN artwork THEN id END) FROM tracks WHERE available=1 AND library_id IN " + active + " AND " + readable +
			" AND " + group + "<>'' GROUP BY 1,2 ORDER BY 1 COLLATE NOCASE,2 COLLATE NOCASE LIMIT ? OFFSET ?"
		rows, err := a.db.QueryContext(r.Context(), query, p.ID, p.ID, limit, offset)
		if err != nil {
			a.failure(w, err)
			return
		}
		defer rows.Close()
		type groupItem struct {
			Name    string `json:"name"`
			Artist  string `json:"artist"`
			Count   int    `json:"tracks"`
			Artwork *int64 `json:"artwork_track_id,omitempty"`
		}
		items := []groupItem{}
		for rows.Next() {
			var item groupItem
			if err = rows.Scan(&item.Name, &item.Artist, &item.Count, &item.Artwork); err != nil {
				a.failure(w, err)
				return
			}
			items = append(items, item)
		}
		if err = rows.Err(); err != nil {
			a.failure(w, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"items": items})
	}
}

func (a *App) canLibrary(ctx context.Context, user, lib int64, write bool) bool {
	if _, ok := a.lookupLibrary(lib); !ok || (write && !a.cfg.Writable) {
		return false
	}
	var result bool
	err := a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND role='admin') OR
	 EXISTS(SELECT 1 FROM library_permissions WHERE user_id=? AND library_id=? AND (?=0 OR can_write=1))`,
		user, user, lib, write).Scan(&result)
	return err == nil && result
}

func (a *App) libraryList(w http.ResponseWriter, r *http.Request) {
	ids, _ := a.activeLibraries()
	items := []library{}
	for _, id := range ids {
		if a.canLibrary(r.Context(), actor(r).ID, id, false) {
			items = append(items, a.libraryAt(id))
		}
	}
	jsonResponse(w, 200, map[string]any{"libraries": items})
}

func safeSegment(part string) bool {
	if part == "" || part == "." || part == ".." || strings.EqualFold(part, internalDirectory) ||
		strings.ContainsAny(part, "/\\:\x00<>|\"?*") || strings.TrimRight(part, " .") != part {
		return false
	}
	for _, ch := range part {
		if ch < 32 {
			return false
		}
	}
	base, _, _ := strings.Cut(strings.ToUpper(part), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return true
}

func safePath(path string) bool {
	if !fs.ValidPath(path) || path == "." {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if !safeSegment(part) {
			return false
		}
	}
	return true
}

func checkPath(root *os.Root, path string, allowNew bool) error {
	if !safePath(path) {
		return fs.ErrPermission
	}
	parts := strings.Split(path, "/")
	for i := range parts {
		info, err := root.Lstat(filepath.Join(parts[:i+1]...))
		if allowNew && i == len(parts)-1 && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fs.ErrPermission
		}
	}
	return nil
}

func (a *App) openTrack(ctx context.Context, id int64) (io.ReadCloser, error) {
	var libID int64
	var path string
	if err := a.db.QueryRowContext(ctx, "SELECT library_id,path FROM tracks WHERE id=? AND available=1", id).Scan(&libID, &path); err != nil {
		return nil, err
	}
	return a.openFile(libID, path)
}

func (a *App) openFile(libID int64, path string) (*os.File, error) {
	lib, ok := a.lookupLibrary(libID)
	if !ok {
		return nil, fs.ErrNotExist
	}
	if err := checkPath(lib.root, path, false); err != nil {
		return nil, err
	}
	file, err := lib.root.Open(filepath.FromSlash(path))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, fs.ErrPermission
	}
	return file, nil
}

func (a *App) stream(w http.ResponseWriter, r *http.Request, user, id int64, download bool) {
	t, err := a.findTrack(r.Context(), user, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	file, err := a.openFile(t.LibraryID, t.Path)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		a.failure(w, err)
		return
	}
	if info.Size() == t.Size && info.ModTime().UnixNano() == t.mtime {
		w.Header().Set("ETag", fmt.Sprintf("%q", t.digest))
	}
	w.Header().Set("Content-Type", formats[strings.ToLower(filepath.Ext(t.Path))])
	if download {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filepath.Base(t.Path)}))
	}
	http.ServeContent(w, r, filepath.Base(t.Path), info.ModTime(), file)
}

func (a *App) streamRoute(download bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if id, ok := pathID(w, r, "id"); ok {
			a.stream(w, r, actor(r).ID, id, download)
		}
	}
}

func (a *App) lyrics(ctx context.Context, user, id int64) (string, error) {
	t, err := a.findTrack(ctx, user, id)
	if err != nil {
		return "", err
	}
	sidecar := strings.TrimSuffix(t.Path, filepath.Ext(t.Path)) + ".lrc"
	file, err := a.openFile(t.LibraryID, sidecar)
	if err == nil {
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, 1<<20))
		return string(data), err
	}
	if t.lyrics == "" {
		return "", fs.ErrNotExist
	}
	return t.lyrics, nil
}

func (a *App) lyricsRoute(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	value, err := a.lyrics(r.Context(), actor(r).ID, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"text": value})
}

func (a *App) artwork(w http.ResponseWriter, r *http.Request, user, id int64) {
	t, err := a.findTrack(r.Context(), user, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	if !t.Artwork || a.cfg.FFmpeg == "" {
		jsonError(w, 404, "artwork not found")
		return
	}
	if img := a.artworkCache.get(t.digest); img != nil {
		sendArtwork(w, img)
		return
	}
	select {
	case a.artworkSlots <- struct{}{}:
		defer func() { <-a.artworkSlots }()
	case <-r.Context().Done():
		return
	}
	if img := a.artworkCache.get(t.digest); img != nil {
		sendArtwork(w, img)
		return
	}
	file, err := a.openFile(t.LibraryID, t.Path)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer file.Close()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.cfg.FFmpeg, "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0", "-map", "0:v:0", "-frames:v", "1", "-vf", "scale=512:512:force_original_aspect_ratio=decrease", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	cmd.Stdin = contextReader{ctx, file}
	img, err := limitedOutput(cmd, 4<<20)
	if err != nil || len(img) == 0 {
		jsonError(w, 404, "could not extract embedded artwork")
		return
	}
	a.artworkCache.put(t.digest, img)
	sendArtwork(w, img)
}

func sendArtwork(w http.ResponseWriter, img []byte) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "private, max-age=600")
	_, _ = w.Write(img)
}

func (a *App) artworkRoute(w http.ResponseWriter, r *http.Request) {
	if id, ok := pathID(w, r, "id"); ok {
		a.artwork(w, r, actor(r).ID, id)
	}
}
