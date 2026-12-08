package musicano

import (
	"context"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"strings"
	"time"
)

type principal struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     string `json:"role"`
	Session  int64  `json:"-"`
}

type contextKey struct{}

func actor(r *http.Request) principal {
	p, _ := r.Context().Value(contextKey{}).(principal)
	return p
}

func access(r *http.Request) (int64, bool) {
	p := actor(r)
	return p.ID, p.Role == "admin"
}

func (a *App) authorize(admin bool, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		value, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || len(value) != 64 {
			jsonError(w, 401, "authentication required")
			return
		}
		var p principal
		err := a.db.QueryRowContext(r.Context(), `
			SELECT users.id, users.username, users.role, sessions.id
			FROM sessions JOIN users ON users.id=sessions.user_id
			WHERE sessions.access_hash=? AND sessions.access_until>?`, hash(value), time.Now().Unix()).
			Scan(&p.ID, &p.Username, &p.Role, &p.Session)
		if errors.Is(err, sql.ErrNoRows) {
			jsonError(w, 401, "invalid or expired access token")
			return
		}
		if err != nil {
			a.failure(w, err)
			return
		}
		if admin && p.Role != "admin" {
			jsonError(w, 403, "administrator access required")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), contextKey{}, p)))
	}
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
	SetupKey string `json:"setup_key"`
}

func validUsername(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func validCredentials(c credentials) bool {
	return validUsername(c.Username) && len(c.Password) >= 12 && len(c.Password) <= 512
}

func hash(s string) []byte {
	sum := sha256.Sum256([]byte(s))
	return sum[:]
}

const iterations = 600000

func passwordHash(password string) string {
	salt := token()
	key, _ := pbkdf2.Key(sha256.New, password, []byte(salt), iterations, 32)
	return salt + ":" + hex.EncodeToString(key)
}

const dummyPassword = "7a14ffc0832817eecbb5e0fb46c1b2e1:ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"

func matchPassword(password, encoded string) bool {
	salt, target, ok := strings.Cut(encoded, ":")
	if !ok {
		return false
	}
	key, _ := pbkdf2.Key(sha256.New, password, []byte(salt), iterations, 32)
	return subtle.ConstantTimeCompare([]byte(target), []byte(hex.EncodeToString(key))) == 1
}

type loginWindow struct {
	until time.Time
	count int
}

type legacyEntry struct {
	id    int64
	until time.Time
}

func (a *App) allowAttempt(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	now := time.Now()
	a.limiterMu.Lock()
	defer a.limiterMu.Unlock()
	for key, window := range a.limiter {
		if now.After(window.until) {
			delete(a.limiter, key)
		}
	}
	entry, exists := a.limiter[host]
	if entry.count >= 30 || (!exists && len(a.limiter) >= 4096) {
		return false
	}
	if !exists {
		entry.until = now.Add(time.Minute)
	}
	entry.count++
	a.limiter[host] = entry
	return true
}

func (a *App) throttle(w http.ResponseWriter, r *http.Request) bool {
	if a.allowAttempt(r) {
		return true
	}
	w.Header().Set("Retry-After", "60")
	jsonError(w, 429, "too many authentication requests")
	return false
}

func (a *App) legacyPassword(r *http.Request, username, password string) (principal, bool) {
	if !validUsername(username) || len(password) > 512 {
		return principal{}, false
	}
	key := string(hash(a.legacySalt + username + "\x00" + password))
	now := time.Now()
	a.limiterMu.Lock()
	for key, cached := range a.legacyKeys {
		if now.After(cached.until) {
			delete(a.legacyKeys, key)
		}
	}
	cached, exists := a.legacyKeys[key]
	a.limiterMu.Unlock()
	if exists {
		var p principal
		err := a.db.QueryRowContext(r.Context(), "SELECT id,username,role FROM users WHERE id=? AND username=?", cached.id, username).Scan(&p.ID, &p.Username, &p.Role)
		return p, err == nil
	}
	if !a.allowAttempt(r) {
		return principal{}, false
	}
	p, ok := a.checkPassword(r.Context(), username, password)
	if ok {
		a.limiterMu.Lock()
		if len(a.legacyKeys) < 512 {
			a.legacyKeys[key] = legacyEntry{p.ID, now.Add(5 * time.Minute)}
		}
		a.limiterMu.Unlock()
	}
	return p, ok
}

func (a *App) setup(w http.ResponseWriter, r *http.Request) {
	if !a.throttle(w, r) {
		return
	}
	var input credentials
	if !decode(w, r, &input) {
		return
	}
	if len(a.cfg.SetupKey) < 16 || subtle.ConstantTimeCompare(hash(input.SetupKey), hash(a.cfg.SetupKey)) != 1 {
		jsonError(w, 403, "setup key unavailable or invalid")
		return
	}
	if !validCredentials(input) {
		jsonError(w, 400, "use a valid username and a password of 12 to 512 bytes")
		return
	}
	result, err := a.db.ExecContext(r.Context(), `
		INSERT INTO users(username,password,role)
		SELECT ?,?,'admin' WHERE NOT EXISTS(SELECT 1 FROM users)`, input.Username, passwordHash(input.Password))
	if err != nil {
		a.failure(w, err)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		a.failure(w, err)
		return
	}
	if count != 1 {
		jsonError(w, 409, "setup already completed")
		return
	}
	jsonResponse(w, 201, map[string]bool{"created": true})
}

func (a *App) checkPassword(ctx context.Context, username, password string) (principal, bool) {
	if !validUsername(username) || len(password) > 512 {
		return principal{}, false
	}
	var p principal
	encoded := dummyPassword
	err := a.db.QueryRowContext(ctx, "SELECT id,username,role,password FROM users WHERE username=?", username).
		Scan(&p.ID, &p.Username, &p.Role, &encoded)
	match := matchPassword(password, encoded)
	return p, err == nil && match
}

type tokens struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func newTokens() tokens { return tokens{token(), token(), 900} }

func (a *App) login(w http.ResponseWriter, r *http.Request) {
	if !a.throttle(w, r) {
		return
	}
	var input credentials
	if !decode(w, r, &input) {
		return
	}
	p, ok := a.checkPassword(r.Context(), input.Username, input.Password)
	if !ok {
		jsonError(w, 401, "invalid username or password")
		return
	}
	t := newTokens()
	now := time.Now().Unix()
	tx, err := a.db.BeginTx(r.Context(), nil)
	if err != nil {
		a.failure(w, err)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(r.Context(), "DELETE FROM sessions WHERE refresh_until<=?", now); err != nil {
		a.failure(w, err)
		return
	}
	_, err = tx.ExecContext(r.Context(), `
		INSERT INTO sessions(user_id,access_hash,refresh_hash,access_until,refresh_until,created_at)
		VALUES(?,?,?,?,?,?)`, p.ID, hash(t.AccessToken), hash(t.RefreshToken), now+int64(t.ExpiresIn), now+30*86400, now)
	if err == nil {
		err = tx.Commit()
	}
	if err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, t)
}

func (a *App) refresh(w http.ResponseWriter, r *http.Request) {
	if !a.throttle(w, r) {
		return
	}
	var input struct {
		RefreshToken string `json:"refresh_token"`
	}
	if !decode(w, r, &input) {
		return
	}
	t := newTokens()
	now := time.Now().Unix()
	result, err := a.db.ExecContext(r.Context(), `
		UPDATE sessions SET access_hash=?,refresh_hash=?,access_until=?
		WHERE refresh_hash=? AND refresh_until>?`, hash(t.AccessToken), hash(t.RefreshToken), now+int64(t.ExpiresIn), hash(input.RefreshToken), now)
	if err != nil {
		a.failure(w, err)
		return
	}
	count, _ := result.RowsAffected()
	if count == 0 {
		jsonError(w, 401, "invalid or expired refresh token")
		return
	}
	jsonResponse(w, 200, t)
}

func (a *App) revoke(w http.ResponseWriter, r *http.Request) {
	p := actor(r)
	id := p.Session
	if r.PathValue("id") != "" {
		var ok bool
		id, ok = pathID(w, r, "id")
		if !ok {
			return
		}
	}
	if _, err := a.db.ExecContext(r.Context(), "DELETE FROM sessions WHERE id=? AND user_id=?", id, p.ID); err != nil {
		a.failure(w, err)
		return
	}
	w.WriteHeader(204)
}

func (a *App) sessions(w http.ResponseWriter, r *http.Request) {
	p := actor(r)
	rows, err := a.db.QueryContext(r.Context(), "SELECT id,created_at,refresh_until FROM sessions WHERE user_id=? AND refresh_until>? ORDER BY id DESC", p.ID, time.Now().Unix())
	if err != nil {
		a.failure(w, err)
		return
	}
	defer rows.Close()
	type session struct {
		ID      int64 `json:"id"`
		Created int64 `json:"created_at"`
		Expires int64 `json:"expires_at"`
		Current bool  `json:"current"`
	}
	items := []session{}
	for rows.Next() {
		var item session
		if err = rows.Scan(&item.ID, &item.Created, &item.Expires); err != nil {
			a.failure(w, err)
			return
		}
		item.Current = item.ID == p.Session
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		a.failure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"sessions": items})
}
