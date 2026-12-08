package musicano

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func preparePrivate(root *os.Root) error {
	if err := root.Mkdir(internalDirectory, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := root.Lstat(internalDirectory)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
		return fs.ErrPermission
	}
	return nil
}

func stage(root *os.Root) (string, *os.File, error) {
	if err := preparePrivate(root); err != nil {
		return "", nil, err
	}
	name := filepath.Join(internalDirectory, "stage-"+token())
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	return name, file, err
}

func (a *App) fileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, fs.ErrPermission):
		jsonError(w, 403, "filesystem operation denied")
	case errors.Is(err, fs.ErrExist):
		jsonError(w, 409, "destination already exists")
	case errors.Is(err, fs.ErrInvalid):
		jsonError(w, 400, "invalid file or path")
	default:
		a.failure(w, err)
	}
}

func (a *App) audit(ctx context.Context, executor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, user int64, action, subject string) error {
	_, err := executor.ExecContext(ctx, "INSERT INTO audit_events(user_id,action,subject,created_at) VALUES(?,?,?,?)", user, action, subject, time.Now().Unix())
	return err
}

func (a *App) upload(w http.ResponseWriter, r *http.Request) {
	libID, err := strconv.ParseInt(r.URL.Query().Get("library_id"), 10, 64)
	dest := r.URL.Query().Get("path")
	if err != nil || !safePath(dest) || formats[strings.ToLower(path.Ext(dest))] == "" {
		jsonError(w, 400, "a library_id and supported relative audio path are required")
		return
	}
	user := actor(r).ID
	if !a.canLibrary(r.Context(), user, libID, true) {
		jsonError(w, 403, "library writes denied")
		return
	}
	root := a.libraryAt(libID).root
	name, file, err := stage(root)
	if err != nil {
		a.fileError(w, err)
		return
	}
	defer root.Remove(name)
	r.Body = http.MaxBytesReader(w, r.Body, a.cfg.UploadLimit)
	count, err := io.Copy(file, r.Body)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		jsonError(w, 413, "upload exceeds server limit")
		return
	}
	if err != nil {
		a.fileError(w, err)
		return
	}
	if count == 0 {
		jsonError(w, 400, "empty audio file")
		return
	}
	a.mutations.Lock()
	defer a.mutations.Unlock()
	if err = checkPath(root, dest, true); err == nil {
		err = root.Link(name, filepath.FromSlash(dest))
	}
	if err != nil {
		a.fileError(w, err)
		return
	}
	a.changed(r.Context(), user, "file.upload", dest)
	jsonResponse(w, 201, map[string]string{"path": dest})
}

func (a *App) mkdir(w http.ResponseWriter, r *http.Request) {
	var input struct {
		LibraryID int64  `json:"library_id"`
		Path      string `json:"path"`
	}
	if !decode(w, r, &input) {
		return
	}
	user := actor(r).ID
	if !a.canLibrary(r.Context(), user, input.LibraryID, true) {
		jsonError(w, 403, "library writes denied")
		return
	}
	root := a.libraryAt(input.LibraryID).root
	a.mutations.Lock()
	defer a.mutations.Unlock()
	err := checkPath(root, input.Path, true)
	if err == nil {
		err = root.Mkdir(filepath.FromSlash(input.Path), 0755)
	}
	if err != nil {
		a.fileError(w, err)
		return
	}
	a.changed(r.Context(), user, "directory.create", input.Path)
	w.WriteHeader(201)
}

func (a *App) changed(ctx context.Context, user int64, action, subject string) {
	if err := a.audit(ctx, a.db, user, action, subject); err != nil {
		a.log.Warn("could not record filesystem audit event")
	}
	a.requestScan()
	a.publish("files.changed")
}

func moveNoReplace(root *os.Root, from, to string) error {
	if err := root.Link(from, to); err != nil {
		return err
	}
	if err := root.Remove(from); err != nil {
		return errors.Join(err, root.Remove(to))
	}
	return nil
}

func (a *App) move(rename bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(w, r, "id")
		if !ok {
			return
		}
		var input struct {
			Name string `json:"name"`
			Path string `json:"path"`
		}
		if !decode(w, r, &input) {
			return
		}
		a.mutations.Lock()
		defer a.mutations.Unlock()
		user := actor(r).ID
		t, err := a.findTrack(r.Context(), user, id)
		if err != nil {
			a.failure(w, err)
			return
		}
		if !a.canLibrary(r.Context(), user, t.LibraryID, true) {
			jsonError(w, 403, "library writes denied")
			return
		}
		dest := input.Path
		if rename {
			if !safeSegment(input.Name) {
				jsonError(w, 400, "invalid name")
				return
			}
			dest = path.Join(path.Dir(t.Path), input.Name)
		}
		if !safePath(dest) || !strings.EqualFold(path.Ext(dest), path.Ext(t.Path)) {
			jsonError(w, 400, "destination must preserve the audio extension")
			return
		}
		root := a.libraryAt(t.LibraryID).root
		if err = checkPath(root, t.Path, false); err == nil {
			err = checkPath(root, dest, true)
		}
		if err != nil {
			a.fileError(w, err)
			return
		}
		var occupied bool
		err = a.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM tracks WHERE library_id=? AND path=?)", t.LibraryID, dest).Scan(&occupied)
		if err != nil {
			a.failure(w, err)
			return
		}
		if occupied {
			jsonError(w, 409, "destination is already indexed")
			return
		}
		from, to := filepath.FromSlash(t.Path), filepath.FromSlash(dest)
		if err = moveNoReplace(root, from, to); err != nil {
			a.fileError(w, err)
			return
		}
		if _, err = a.db.Exec("UPDATE tracks SET path=? WHERE id=?", dest, id); err != nil {
			a.fileError(w, errors.Join(err, moveNoReplace(root, to, from)))
			return
		}
		a.changed(r.Context(), user, "file.move", dest)
		w.WriteHeader(204)
	}
}

func (a *App) trashTrack(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if r.Header.Get("X-Musicano-Confirm") != "trash" {
		jsonError(w, 400, "trash confirmation required")
		return
	}
	a.mutations.Lock()
	defer a.mutations.Unlock()
	user := actor(r).ID
	t, err := a.findTrack(r.Context(), user, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	if !a.canLibrary(r.Context(), user, t.LibraryID, true) {
		jsonError(w, 403, "library writes denied")
		return
	}
	root := a.libraryAt(t.LibraryID).root
	if err = checkPath(root, t.Path, false); err == nil {
		err = preparePrivate(root)
	}
	if err != nil {
		a.fileError(w, err)
		return
	}
	key := token()
	stored := internalDirectory + "/trash-" + key
	_, err = a.db.Exec("INSERT INTO trash VALUES(?,?,?,?,?,?,'pending')", key, id, t.LibraryID, t.Path, stored, time.Now().Unix())
	if err != nil {
		a.failure(w, err)
		return
	}
	from, to := filepath.FromSlash(t.Path), filepath.FromSlash(stored)
	if err = moveNoReplace(root, from, to); err != nil {
		_ = a.recoverTrashRecord(trashRecord{key, id, t.LibraryID, t.Path, stored, "pending"})
		a.fileError(w, err)
		return
	}
	if err = a.commitTrash(trashRecord{key, id, t.LibraryID, t.Path, stored, "pending"}, false); err != nil {
		a.requestScan()
		a.fileError(w, err)
		return
	}
	a.changed(r.Context(), user, "file.trash", t.Path)
	jsonResponse(w, 200, map[string]string{"id": key})
}

type trashItem struct {
	ID        string `json:"id"`
	TrackID   int64  `json:"track_id"`
	LibraryID int64  `json:"library_id"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"created_at"`
}

func (a *App) trashList(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	user := actor(r).ID
	_, active := a.activeLibraries()
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id,track_id,library_id,path,created_at FROM trash
		WHERE state='ready' AND library_id IN `+active+` AND (?=1 OR library_id IN
		 (SELECT library_id FROM library_permissions WHERE user_id=? AND can_write=1))
		ORDER BY created_at DESC,id LIMIT ? OFFSET ?`, actor(r).Role == "admin", user, limit, offset)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	result := []trashItem{}
	for rows.Next() {
		var item trashItem
		if err = rows.Scan(&item.ID, &item.TrackID, &item.LibraryID, &item.Path, &item.CreatedAt); err != nil {
			a.failure(w, err)
			return
		}
		result = append(result, item)
	}
	if err = rows.Err(); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": result})
}

func (a *App) restore(w http.ResponseWriter, r *http.Request) {
	a.mutations.Lock()
	defer a.mutations.Unlock()
	key := r.PathValue("id")
	user := actor(r).ID
	var libID, trackID int64
	var orig, stored string
	err := a.db.QueryRow("SELECT library_id,track_id,path,stored_path FROM trash WHERE id=? AND state='ready'", key).Scan(&libID, &trackID, &orig, &stored)
	if err != nil {
		a.failure(w, err)
		return
	}
	if !a.canLibrary(r.Context(), user, libID, true) {
		jsonError(w, 403, "library writes denied")
		return
	}
	root := a.libraryAt(libID).root
	if err = preparePrivate(root); err == nil {
		err = checkPath(root, orig, true)
	}
	if err != nil {
		a.fileError(w, err)
		return
	}
	var occupied bool
	if err = a.db.QueryRow("SELECT EXISTS(SELECT 1 FROM tracks WHERE library_id=? AND path=?)", libID, orig).Scan(&occupied); err != nil {
		a.failure(w, err)
		return
	}
	if occupied {
		jsonError(w, 409, "destination is already indexed")
		return
	}
	_, err = a.db.Exec("UPDATE trash SET state='restoring' WHERE id=?", key)
	if err != nil {
		a.failure(w, err)
		return
	}
	from, to := filepath.FromSlash(stored), filepath.FromSlash(orig)
	record := trashRecord{key, trackID, libID, orig, stored, "restoring"}
	if err = moveNoReplace(root, from, to); err != nil {
		_ = a.recoverTrashRecord(record)
		a.fileError(w, err)
		return
	}
	if err = a.commitTrash(record, true); err != nil {
		a.requestScan()
		a.fileError(w, err)
		return
	}
	a.changed(r.Context(), user, "file.restore", orig)
	w.WriteHeader(204)
}
