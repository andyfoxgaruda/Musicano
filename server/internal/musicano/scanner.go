package musicano

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

const internalDirectory = ".musicano"

var formats = map[string]string{
	".flac": "audio/flac", ".alac": "audio/mp4", ".mp3": "audio/mpeg", ".aac": "audio/aac",
	".m4a": "audio/mp4", ".wav": "audio/wav", ".aiff": "audio/aiff", ".aif": "audio/aiff",
	".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg", ".wv": "audio/wavpack",
	".ape": "audio/ape", ".dsf": "audio/dsf", ".dff": "audio/dff",
}

type scanStatus struct {
	LibraryID  int64  `json:"library_id,omitempty"`
	Pending    bool   `json:"pending"`
	Running    bool   `json:"running"`
	Scanned    int    `json:"scanned"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	Error      string `json:"error,omitempty"`
}

func (a *App) requestScan() { a.queueScan(0, false) }

func (a *App) queueScan(id int64, force bool) {
	a.scanMu.Lock()
	if id == 0 {
		a.scanAll = true
	} else {
		a.scanPending[id] = a.scanPending[id] || force
	}
	a.scanMu.Unlock()
	select {
	case a.scanWake <- struct{}{}:
	default:
	}
}

func (a *App) scanStatus() scanStatus {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	status := a.scan
	status.Pending = a.scanAll || len(a.scanPending) > 0
	return status
}

func (a *App) runScanner(ctx context.Context) {
	if a.cfg.ScanOnStart {
		a.requestScan()
	}
	ticker := time.NewTicker(a.cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.requestScan()
		case <-a.scanWake:
			a.scanMu.Lock()
			all, targets := a.scanAll, a.scanPending
			a.scanAll, a.scanPending = false, make(map[int64]bool)
			a.scanMu.Unlock()
			if all || len(targets) != 0 {
				a.scanTargets(ctx, all, targets)
			}
		}
	}
}

func (a *App) scanOnce(ctx context.Context) { a.scanTargets(ctx, true, nil) }

func (a *App) scanTargets(ctx context.Context, all bool, targets map[int64]bool) {
	a.scanMu.Lock()
	a.scan = scanStatus{Running: true, StartedAt: time.Now().Unix()}
	a.scanMu.Unlock()
	a.publish("scan.started")
	var failed bool
	a.mutations.Lock()
	a.recoverTrash(ctx)
	a.mutations.Unlock()
	for _, lib := range a.librarySnapshot() {
		force, selected := targets[lib.ID]
		if !all && !selected {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		a.scanMu.Lock()
		a.scan.LibraryID = lib.ID
		a.scanMu.Unlock()
		a.mutations.Lock()
		err := a.scanLibrary(ctx, lib, force)
		a.mutations.Unlock()
		if err != nil {
			failed = true
			a.log.Warn("library scan interrupted", "library_id", lib.ID)
		}
	}
	a.scanMu.Lock()
	a.scan.Running = false
	a.scan.LibraryID = 0
	a.scan.FinishedAt = time.Now().Unix()
	if failed || ctx.Err() != nil {
		a.scan.Error = "scan interrupted; retry to finish reconciliation"
	}
	a.scanMu.Unlock()
	a.publish("scan.finished")
	a.publish("library.changed")
	if a.analysisWake != nil {
		a.analysisWake()
	}
}

func (a *App) scanLibrary(ctx context.Context, lib library, force bool) error {
	generation := token()
	err := fs.WalkDir(lib.root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() && path != "." && strings.EqualFold(entry.Name(), internalDirectory) {
			return fs.SkipDir
		}
		if !entry.Type().IsRegular() || formats[strings.ToLower(filepath.Ext(path))] == "" {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if err = a.index(ctx, lib, path, info, generation, force); err != nil {
			return err
		}
		a.scanMu.Lock()
		a.scan.Scanned++
		a.scanMu.Unlock()
		return nil
	})
	if err != nil {
		return err
	}
	_, err = a.db.ExecContext(ctx, "UPDATE tracks SET available=0 WHERE library_id=? AND seen<>? AND available=1", lib.ID, generation)
	return err
}

func (a *App) index(ctx context.Context, lib library, path string, info fs.FileInfo, generation string, force bool) error {
	var id, size, mtime int64
	err := a.db.QueryRowContext(ctx, "SELECT id,size,mtime FROM tracks WHERE library_id=? AND path=?", lib.ID, path).Scan(&id, &size, &mtime)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if !force && id != 0 && size == info.Size() && mtime == info.ModTime().UnixNano() {
		_, err = a.db.ExecContext(ctx, `
			UPDATE tracks SET available=1,seen=?
			WHERE id=? AND NOT EXISTS(SELECT 1 FROM trash WHERE track_id=?)
		`, generation, id, id)
		return err
	}
	file, err := lib.root.Open(filepath.FromSlash(path))
	if err != nil {
		return err
	}
	defer file.Close()
	check := sha256.New()
	if _, err = io.Copy(check, contextReader{ctx, file}); err != nil {
		return err
	}
	digest := hex.EncodeToString(check.Sum(nil))
	meta := a.probe(ctx, file, path, digest)
	current, err := file.Stat()
	if err != nil {
		return err
	}
	if current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return errors.New("file changed while indexing")
	}
	if id == 0 {
		id, err = a.movedID(ctx, lib, digest)
		if err != nil {
			return err
		}
	}
	values := []any{lib.ID, path, meta.Title, meta.Artist, meta.Album, meta.AlbumArtist, meta.Genre, meta.Format,
		meta.TrackNo, meta.Disc, meta.Year, info.Size(), info.ModTime().UnixNano(), meta.AudioDigest, digest, generation,
		meta.DurationMS, meta.SampleRate, meta.BitDepth, meta.Bitrate, meta.Artwork, meta.Lyrics}
	if id != 0 {
		_, err = a.db.ExecContext(ctx, `
			UPDATE tracks SET library_id=?,path=?,title=?,artist=?,album=?,album_artist=?,genre=?,format=?,
			track_no=?,disc=?,year=?,size=?,mtime=?,digest=?,file_digest=?,seen=?,duration_ms=?,sample_rate=?,
			bit_depth=?,bitrate=?,artwork=?,lyrics=?,available=1 WHERE id=? AND NOT EXISTS(SELECT 1 FROM trash WHERE track_id=tracks.id)`, append(values, id)...)
	} else {
		_, err = a.db.ExecContext(ctx, `
			INSERT INTO tracks(library_id,path,title,artist,album,album_artist,genre,format,track_no,disc,year,
			size,mtime,digest,file_digest,seen,duration_ms,sample_rate,bit_depth,bitrate,artwork,lyrics,created_at)
			VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, append(values, time.Now().Unix())...)
	}
	return err
}

func (a *App) movedID(ctx context.Context, target library, digest string) (int64, error) {
	rows, err := a.db.QueryContext(ctx, `
		SELECT id,library_id,path FROM tracks
		WHERE file_digest=? AND NOT EXISTS(SELECT 1 FROM trash WHERE track_id=tracks.id)`, digest)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var found int64
	for rows.Next() {
		var id, libraryID int64
		var path string
		if err = rows.Scan(&id, &libraryID, &path); err != nil {
			return 0, err
		}
		if libraryID != target.ID {
			continue
		}
		if _, err = target.root.Lstat(filepath.FromSlash(path)); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		if found != 0 {
			return 0, nil
		}
		found = id
	}
	return found, rows.Err()
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

func (a *App) runWatcher(ctx context.Context) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		a.log.Warn("filesystem watch unavailable")
		return
	}
	defer watcher.Close()
	add := func(path string) {
		filepath.WalkDir(path, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return nil
			}
			if strings.EqualFold(entry.Name(), internalDirectory) {
				return filepath.SkipDir
			}
			if err := watcher.Add(path); err != nil {
				a.log.Warn("could not add filesystem watch")
			}
			return nil
		})
	}
	watched := map[int64]bool{}
	addLibraries := func() {
		for _, lib := range a.librarySnapshot() {
			if !watched[lib.ID] {
				add(lib.root.Name())
				watched[lib.ID] = true
			}
		}
	}
	addLibraries()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.watchWake:
			addLibraries()
		case <-timer.C:
			a.requestScan()
		case _, ok := <-watcher.Errors:
			if !ok {
				return
			}
			a.requestScan()
		case event, ok := <-watcher.Events:
			if !ok {
				return
			}
			if strings.EqualFold(filepath.Base(event.Name), internalDirectory) {
				continue
			}
			if event.Has(fsnotify.Create) {
				add(event.Name)
			}
			if !event.Has(fsnotify.Chmod) || event.Op != fsnotify.Chmod {
				timer.Reset(750 * time.Millisecond)
			}
		}
	}
}
