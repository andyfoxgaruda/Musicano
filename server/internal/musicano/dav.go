package musicano

import (
	"context"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/webdav"
)

func (a *App) legacyPrincipal(r *http.Request) (principal, bool) {
	if !a.cfg.LegacyAuth {
		return principal{}, false
	}
	// Legacy clients may send form fields or HTTP Basic credentials.
	username, password, basic := r.BasicAuth()
	if !basic {
		username, password = r.FormValue("u"), r.FormValue("p")
		if value, encoded := strings.CutPrefix(password, "enc:"); encoded {
			decoded, err := hex.DecodeString(value)
			if err != nil {
				return principal{}, false
			}
			password = string(decoded)
		}
	}
	return a.legacyPassword(r, username, password)
}

type davFS struct {
	app  *App
	user int64
}

func (d davFS) library(ctx context.Context, name string) (library, string, error) {
	label, path, _ := strings.Cut(strings.TrimPrefix(name, "/"), "/")
	for _, lib := range d.app.librarySnapshot() {
		if label == lib.Name && d.app.canLibrary(ctx, d.user, lib.ID, false) {
			if path == "" {
				return lib, ".", nil
			}
			if !safePath(path) {
				return library{}, "", fs.ErrPermission
			}
			return lib, path, nil
		}
	}
	return library{}, "", fs.ErrNotExist
}

func (d davFS) OpenFile(ctx context.Context, name string, flag int, mode os.FileMode) (webdav.File, error) {
	if flag != os.O_RDONLY {
		return nil, fs.ErrPermission
	}
	if name == "/" {
		var items []os.FileInfo
		ids, _ := d.app.activeLibraries()
		for _, id := range ids {
			if !d.app.canLibrary(ctx, d.user, id, false) {
				continue
			}
			item := d.app.libraryAt(id)
			info, err := item.root.Stat(".")
			if err != nil {
				return nil, err
			}
			items = append(items, aliasInfo{info, item.Name})
		}
		return &virtualDir{items: items}, nil
	}
	lib, path, err := d.library(ctx, name)
	if err != nil {
		return nil, err
	}
	if path != "." {
		if err = checkPath(lib.root, path, false); err != nil {
			return nil, err
		}
	}
	file, err := lib.root.Open(filepath.FromSlash(path))
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		file.Close()
		return nil, fs.ErrPermission
	}
	return filteredDAV{file}, nil
}

func (d davFS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	file, err := d.OpenFile(ctx, name, os.O_RDONLY, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return file.Stat()
}
func (davFS) Mkdir(context.Context, string, os.FileMode) error { return fs.ErrPermission }
func (davFS) RemoveAll(context.Context, string) error          { return fs.ErrPermission }
func (davFS) Rename(context.Context, string, string) error     { return fs.ErrPermission }

type aliasInfo struct {
	os.FileInfo
	name string
}

func (i aliasInfo) Name() string { return i.name }

type rootInfo struct{}

func (rootInfo) Name() string       { return "" }
func (rootInfo) Size() int64        { return 0 }
func (rootInfo) Mode() os.FileMode  { return os.ModeDir | 0555 }
func (rootInfo) ModTime() time.Time { return time.Time{} }
func (rootInfo) IsDir() bool        { return true }
func (rootInfo) Sys() any           { return nil }

type virtualDir struct {
	items []os.FileInfo
	index int
}

func (d *virtualDir) Close() error                   { return nil }
func (d *virtualDir) Read([]byte) (int, error)       { return 0, fs.ErrInvalid }
func (d *virtualDir) Write([]byte) (int, error)      { return 0, fs.ErrPermission }
func (d *virtualDir) Seek(int64, int) (int64, error) { return 0, fs.ErrInvalid }
func (d *virtualDir) Stat() (os.FileInfo, error)     { return rootInfo{}, nil }
func (d *virtualDir) Readdir(n int) ([]os.FileInfo, error) {
	if n <= 0 {
		out := d.items[d.index:]
		d.index = len(d.items)
		return out, nil
	}
	if d.index == len(d.items) {
		return nil, io.EOF
	}
	end := min(d.index+n, len(d.items))
	out := d.items[d.index:end]
	d.index = end
	return out, nil
}

type filteredDAV struct{ *os.File }

func (f filteredDAV) Readdir(n int) ([]os.FileInfo, error) {
	var out []os.FileInfo
	for {
		items, err := f.File.Readdir(n)
		for _, item := range items {
			if safeSegment(item.Name()) && (item.IsDir() || item.Mode().IsRegular()) {
				out = append(out, item)
			}
		}
		if n <= 0 || len(out) > 0 || err != nil {
			return out, err
		}
	}
}

func (a *App) dav() http.Handler {
	locks := webdav.NewMemLS()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		var p principal
		if ok {
			p, ok = a.legacyPassword(r, user, password)
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", `Basic realm="Musicano", charset="UTF-8"`)
			http.Error(w, "authentication required", 401)
			return
		}
		d := davFS{a, p.ID}
		r = r.WithContext(context.WithValue(r.Context(), contextKey{}, p))
		switch r.Method {
		case "GET", "HEAD", "PROPFIND":
			if r.Method == "PROPFIND" && (r.Header.Get("Depth") == "" || r.Header.Get("Depth") == "infinity") {
				http.Error(w, "Depth must be 0 or 1", 403)
				return
			}
			handler := &webdav.Handler{Prefix: "/dav", FileSystem: d, LockSystem: locks}
			handler.ServeHTTP(w, r)
		case "OPTIONS":
			w.Header().Set("DAV", "1")
			w.Header().Set("Allow", "OPTIONS, GET, HEAD, PROPFIND, PUT, MKCOL, MOVE, DELETE")
			w.WriteHeader(204)
		case "PUT", "MKCOL", "MOVE", "DELETE":
			a.davWrite(w, r, d)
		default:
			http.Error(w, "method not allowed", 405)
		}
	})
}

func (a *App) davWrite(w http.ResponseWriter, r *http.Request, d davFS) {
	lib, source, err := d.library(r.Context(), strings.TrimPrefix(r.URL.Path, "/dav"))
	if err != nil {
		a.fileError(w, err)
		return
	}
	if source == "." || !a.canLibrary(r.Context(), d.user, lib.ID, true) {
		jsonError(w, 403, "library writes denied")
		return
	}
	if r.Method == "PUT" {
		q := r.URL.Query()
		q.Set("library_id", strconv.FormatInt(lib.ID, 10))
		q.Set("path", source)
		r.URL.RawQuery = q.Encode()
		a.upload(w, r)
		return
	}
	if r.Method == "MKCOL" {
		if r.ContentLength != 0 {
			jsonError(w, 415, "collection request body is unsupported")
			return
		}
		a.mutations.Lock()
		defer a.mutations.Unlock()
		err = checkPath(lib.root, source, true)
		if err == nil {
			err = lib.root.Mkdir(filepath.FromSlash(source), 0755)
		}
		if err != nil {
			a.fileError(w, err)
			return
		}
		a.changed(r.Context(), d.user, "dav.mkdir", source)
		w.WriteHeader(201)
		return
	}
	var id int64
	err = a.db.QueryRowContext(r.Context(), "SELECT id FROM tracks WHERE library_id=? AND path=? AND available=1", lib.ID, source).Scan(&id)
	if err != nil {
		a.failure(w, err)
		return
	}
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	if r.Method == "DELETE" {
		r.Header.Set("X-Musicano-Confirm", "trash")
		a.trashTrack(w, r)
		return
	}
	target, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || target.User != nil || (target.Host != "" && !strings.EqualFold(target.Host, r.Host)) || !strings.HasPrefix(target.Path, "/dav/") {
		jsonError(w, 400, "invalid DAV destination")
		return
	}
	destination, dest, err := d.library(r.Context(), strings.TrimPrefix(target.Path, "/dav"))
	if err != nil || destination.ID != lib.ID || dest == "." || dest == source {
		jsonError(w, 403, "only moves within one library are supported")
		return
	}
	encoded := strconv.Quote(dest)
	r.Body = io.NopCloser(strings.NewReader(`{"path":` + encoded + `}`))
	a.move(false)(w, r)
}
