package musicano

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (a *App) lookupLibrary(id int64) (library, bool) {
	a.libraryMu.RLock()
	defer a.libraryMu.RUnlock()
	lib, ok := a.libraries[id]
	return lib, ok
}

func (a *App) libraryAt(id int64) library {
	lib, _ := a.lookupLibrary(id)
	return lib
}

func (a *App) librarySnapshot() []library {
	ids, _ := a.activeLibraries()
	items := make([]library, 0, len(ids))
	for _, id := range ids {
		items = append(items, a.libraryAt(id))
	}
	return items
}

func (a *App) managedRoot(relative string) (*os.Root, error) {
	if !safePath(relative) {
		return nil, errors.New("enter a relative folder under the library parent")
	}
	parent, err := os.OpenRoot(a.libraryParent)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	return parent.OpenRoot(filepath.FromSlash(relative))
}

func (a *App) loadManagedLibraries(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "SELECT id,name,root FROM libraries JOIN managed_libraries ON id=library_id ORDER BY id")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item library
		var path string
		if err := rows.Scan(&item.ID, &item.Name, &path); err != nil {
			return err
		}
		if _, configured := a.libraries[item.ID]; configured {
			continue
		}
		relative, err := filepath.Rel(a.libraryParent, path)
		if err != nil {
			continue
		}
		canonical, err := filepath.EvalSymlinks(path)
		if err != nil || filepath.Clean(path) != canonical || a.overlapsLibrary(path) {
			a.log.Warn("managed library unavailable", "library_id", item.ID)
			continue
		}
		item.root, err = a.managedRoot(filepath.ToSlash(relative))
		if err != nil {
			a.log.Warn("managed library unavailable", "library_id", item.ID)
			continue
		}
		a.libraries[item.ID] = item
	}
	return rows.Err()
}

func (a *App) overlapsLibrary(path string) bool {
	for _, lib := range a.librarySnapshot() {
		if overlaps(lib.root.Name(), path) {
			return true
		}
	}
	return false
}

func (a *App) adminLibraries(w http.ResponseWriter, r *http.Request) {
	type item struct {
		library
		Path   string `json:"path"`
		Tracks int    `json:"tracks"`
	}
	_, active := a.activeLibraries()
	rows, err := a.db.QueryContext(r.Context(), "SELECT library_id,COUNT(*) FROM tracks WHERE available=1 AND library_id IN "+active+" GROUP BY library_id")
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	counts := map[int64]int{}
	for rows.Next() {
		var id int64
		var count int
		if err := rows.Scan(&id, &count); err != nil {
			a.failure(w, err)
			return
		}
		counts[id] = count
	}
	if err := rows.Err(); err != nil {
		a.failure(w, err)
		return
	}
	items := []item{}
	for _, lib := range a.librarySnapshot() {
		items = append(items, item{lib, filepath.Clean(lib.root.Name()), counts[lib.ID]})
	}
	jsonResponse(w, 200, map[string]any{"libraries": items, "library_parent": a.libraryParent})
}

func (a *App) adminAddLibrary(w http.ResponseWriter, r *http.Request) {
	if a.libraryParent == "" {
		jsonError(w, 409, "set MUSICANO_LIBRARY_PARENT to add libraries here")
		return
	}
	var input struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if !decode(w, r, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if !safeSegment(name) || len(name) > 128 || !safePath(input.Path) {
		jsonError(w, 400, "enter a name and relative library folder")
		return
	}
	a.libraryEdit.Lock()
	defer a.libraryEdit.Unlock()
	path := filepath.Join(a.libraryParent, filepath.FromSlash(input.Path))
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || path != canonical {
		jsonError(w, 400, "library folder is unavailable or uses a symbolic link")
		return
	}
	if a.overlapsLibrary(path) {
		jsonError(w, 409, "library folder overlaps an existing library")
		return
	}
	root, err := a.managedRoot(input.Path)
	if err != nil {
		jsonError(w, 400, "library folder cannot be opened")
		return
	}
	item := library{Name: name, root: root}
	if err := a.registerLibrary(r.Context(), &item, path); err != nil {
		root.Close()
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, 409, "library name already in use")
		} else {
			a.failure(w, err)
		}
		return
	}
	a.libraryMu.Lock()
	a.libraries[item.ID] = item
	a.libraryMu.Unlock()
	select {
	case a.watchWake <- struct{}{}:
	default:
	}
	a.queueScan(item.ID, false)
	jsonResponse(w, 201, item)
}

func (a *App) registerLibrary(ctx context.Context, item *library, path string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	err = tx.QueryRowContext(ctx, `
		INSERT INTO libraries(name,root)
		SELECT ?,? WHERE NOT EXISTS(SELECT 1 FROM libraries WHERE name=? COLLATE NOCASE AND root<>?)
		ON CONFLICT(root) DO UPDATE SET name=excluded.name RETURNING id`,
		item.Name, path, item.Name, path).Scan(&item.ID)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO managed_libraries VALUES(?) ON CONFLICT DO NOTHING", item.ID); err != nil {
		return err
	}
	return tx.Commit()
}

func (a *App) adminRenameLibrary(w http.ResponseWriter, r *http.Request) {
	id, valid := pathID(w, r, "id")
	if !valid {
		return
	}
	var input struct {
		Name string `json:"name"`
	}
	if !decode(w, r, &input) {
		return
	}
	name := strings.TrimSpace(input.Name)
	if !safeSegment(name) || len(name) > 128 {
		jsonError(w, 400, "enter a library name up to 128 bytes")
		return
	}
	a.libraryEdit.Lock()
	defer a.libraryEdit.Unlock()
	item, ok := a.lookupLibrary(id)
	if !ok {
		jsonError(w, 404, "library not found")
		return
	}
	var renamed string
	err := a.db.QueryRowContext(r.Context(), `UPDATE libraries SET name=? WHERE id=?
		AND NOT EXISTS(SELECT 1 FROM libraries WHERE id<>? AND name=? COLLATE NOCASE)
		RETURNING name`, name, id, id, name).Scan(&renamed)
	if errors.Is(err, sql.ErrNoRows) {
		jsonError(w, 409, "library name already in use")
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	item.Name = renamed
	a.libraryMu.Lock()
	a.libraries[id] = item
	a.libraryMu.Unlock()
	a.publish("library.changed")
	jsonResponse(w, 200, item)
}
