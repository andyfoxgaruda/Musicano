package musicano

import (
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func (a *App) serverInfo(w http.ResponseWriter, r *http.Request) {
	var setupRequired bool
	err := a.db.QueryRowContext(r.Context(), "SELECT NOT EXISTS(SELECT 1 FROM users)").Scan(&setupRequired)
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"id": a.id, "name": a.cfg.Name, "setup_required": setupRequired})
}

func (a *App) health(w http.ResponseWriter, r *http.Request) {
	if err := a.db.PingContext(r.Context()); err != nil {
		jsonError(w, 503, "database unavailable")
		return
	}
	jsonResponse(w, 200, map[string]string{"status": "ok"})
}

func (a *App) adminStatus(w http.ResponseWriter, r *http.Request) {
	_, active := a.activeLibraries()
	var tracks, duplicates, users int
	err := a.db.QueryRowContext(r.Context(), `
	 SELECT COUNT(*), COUNT(*)-COUNT(DISTINCT file_digest) FROM tracks WHERE available=1 AND library_id IN `+active).
		Scan(&tracks, &duplicates)
	if err == nil {
		err = a.db.QueryRowContext(r.Context(), "SELECT COUNT(*) FROM users").Scan(&users)
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"tracks": tracks, "duplicate_files": duplicates, "users": users, "scan": a.scanStatus(), "writable": a.cfg.Writable, "webdav": a.cfg.WebDAV})
}

func (a *App) adminSettings(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, 200, map[string]any{
		"scan_on_start": a.cfg.ScanOnStart, "watch_files": a.cfg.Watch, "scan_interval": a.cfg.Interval.String(),
		"writable": a.cfg.Writable, "webdav": a.cfg.WebDAV, "legacy_password_auth": a.cfg.LegacyAuth,
		"analysis_enabled": a.cfg.FFmpeg != "", "probe_enabled": a.cfg.FFprobe != "", "upload_limit": a.cfg.UploadLimit,
	})
}

func (a *App) adminLogs(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	rows, err := a.db.QueryContext(r.Context(), `SELECT id,user_id,action,subject,created_at FROM audit_events
	 ORDER BY created_at DESC,id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	type entry struct {
		ID        int64  `json:"id"`
		UserID    *int64 `json:"user_id"`
		Action    string `json:"action"`
		Subject   string `json:"subject"`
		CreatedAt int64  `json:"created_at"`
	}
	items := []entry{}
	for rows.Next() {
		var item entry
		if err = rows.Scan(&item.ID, &item.UserID, &item.Action, &item.Subject, &item.CreatedAt); err != nil {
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

func (a *App) adminUsers(w http.ResponseWriter, r *http.Request) {
	limit, offset := page(r)
	rows, err := a.db.QueryContext(r.Context(), "SELECT id,username,role FROM users ORDER BY id LIMIT ? OFFSET ?", limit, offset)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	users := []principal{}
	for rows.Next() {
		var p principal
		if err = rows.Scan(&p.ID, &p.Username, &p.Role); err != nil {
			a.failure(w, err)
			return
		}
		users = append(users, p)
	}
	if err = rows.Err(); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"users": users})
}

func (a *App) adminAddUser(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if !decode(w, r, &input) {
		return
	}
	if !validCredentials(credentials{Username: input.Username, Password: input.Password}) || (input.Role != "admin" && input.Role != "" && input.Role != "user") {
		jsonError(w, 400, "invalid account details")
		return
	}
	if input.Role == "" {
		input.Role = "user"
	}
	p := principal{Username: input.Username, Role: input.Role}
	err := a.db.QueryRowContext(r.Context(), `
		INSERT INTO users(username,password,role) VALUES(?,?,?) ON CONFLICT DO NOTHING RETURNING id`,
		p.Username, passwordHash(input.Password), p.Role).Scan(&p.ID)
	if errors.Is(err, sql.ErrNoRows) {
		jsonError(w, 409, "username already exists")
		return
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 201, p)
}

func (a *App) adminDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if id == actor(r).ID {
		jsonError(w, 400, "cannot remove the active administrator")
		return
	}
	if r.Header.Get("X-Musicano-Confirm") != "delete-user" {
		jsonError(w, 400, "user deletion confirmation required")
		return
	}
	result, err := a.db.ExecContext(r.Context(), `DELETE FROM users WHERE id=?
	 AND (role<>'admin' OR (SELECT COUNT(*) FROM users WHERE role='admin')>1)`, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		jsonError(w, 409, "account unavailable or last administrator")
		return
	}
	w.WriteHeader(204)
}

func (a *App) permission(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	libID, ok := pathID(w, r, "library")
	if !ok {
		return
	}
	if _, ok = a.lookupLibrary(libID); !ok {
		jsonError(w, 404, "library not found")
		return
	}
	var input struct {
		Read  bool `json:"read"`
		Write bool `json:"write"`
	}
	if !decode(w, r, &input) {
		return
	}
	if input.Write && !input.Read {
		jsonError(w, 400, "write permission requires read permission")
		return
	}
	var err error
	if input.Read {
		_, err = a.db.ExecContext(r.Context(), `
			INSERT INTO library_permissions(user_id,library_id,can_write)
			SELECT id,?,? FROM users WHERE id=?
			ON CONFLICT(user_id,library_id) DO UPDATE SET can_write=excluded.can_write`, libID, input.Write, id)
	} else {
		_, err = a.db.ExecContext(r.Context(), "DELETE FROM library_permissions WHERE user_id=? AND library_id=?", id, libID)
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *App) backup(w http.ResponseWriter, r *http.Request) {
	dir := filepath.Join(a.cfg.Data, "backups")
	if err := os.MkdirAll(dir, 0700); err != nil {
		a.failure(w, err)
		return
	}
	name := "musicano-" + time.Now().UTC().Format("20060102T150405Z") + "-" + token()[:12] + ".sqlite"
	full := filepath.Join(dir, name)
	if _, err := a.db.ExecContext(r.Context(), "VACUUM INTO ?", full); err != nil {
		a.failure(w, err)
		return
	}
	if err := os.Chmod(full, 0600); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 201, map[string]string{"file": name})
}

func (a *App) adminScanLibrary(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	if _, ok := a.lookupLibrary(id); !ok {
		jsonError(w, 404, "library not found")
		return
	}
	force := r.URL.Query().Get("mode") == "verify"
	if mode := r.URL.Query().Get("mode"); mode != "" && mode != "verify" {
		jsonError(w, 400, "invalid scan mode")
		return
	}
	a.queueScan(id, force)
	w.WriteHeader(http.StatusAccepted)
}

func (a *App) adminConnections(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, 200, map[string]any{
		"listen_address":       a.cfg.Address,
		"public_url":           a.cfg.PublicURL,
		"webdav":               a.cfg.WebDAV,
		"legacy_password_auth": a.cfg.LegacyAuth,
		"writable":             a.cfg.Writable,
	})
}
