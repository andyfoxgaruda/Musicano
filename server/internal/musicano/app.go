package musicano

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
	"musicano/internal/external"
)

//go:embed schema.sql
var schema string

type library struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	root *os.Root
}

type App struct {
	cfg           Config
	db            *sql.DB
	log           *slog.Logger
	id            string
	libraries     map[int64]library
	libraryMu     sync.RWMutex
	libraryEdit   sync.Mutex
	stopWorkers   context.CancelFunc
	workers       sync.WaitGroup
	libraryParent string
	autoSetupKey  string
	watchWake     chan struct{}
	scanAll       bool
	scanPending   map[int64]bool
	mutations     sync.Mutex
	scanMu        sync.Mutex
	scan          scanStatus
	scanWake      chan struct{}
	limiterMu     sync.Mutex
	limiter       map[string]loginWindow
	legacyKeys    map[string]legacyEntry
	legacySalt    string
	analysisWake  func()
	musicBrainz   *external.MusicBrainz
	listenBrainz  *external.ListenBrainz
	eventMu       sync.Mutex
	watchers      map[chan string]struct{}
	artworkCache  artworkCache
	artworkSlots  chan struct{}
}

func Open(ctx context.Context, cfg Config, logger *slog.Logger) (*App, error) {
	if cfg.Interval <= 0 {
		cfg.Interval = 6 * time.Hour
	}
	if cfg.UploadLimit <= 0 {
		cfg.UploadLimit = 2 << 30
	}
	if logger == nil {
		logger = slog.Default()
	}
	if err := os.MkdirAll(cfg.Data, 0700); err != nil {
		return nil, err
	}
	data, err := filepath.Abs(cfg.Data)
	if err != nil {
		return nil, err
	}
	data, err = filepath.EvalSymlinks(data)
	if err != nil {
		return nil, err
	}
	dbPath := filepath.ToSlash(filepath.Join(data, "musicano.db"))
	if !strings.HasPrefix(dbPath, "/") {
		dbPath = "/" + dbPath
	}
	u := url.URL{Scheme: "file", Path: dbPath}
	db, err := sql.Open("sqlite", u.String()+"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(8)
	a := &App{cfg: cfg, db: db, log: logger, libraries: map[int64]library{}, scanWake: make(chan struct{}, 1), watchWake: make(chan struct{}, 1), scanPending: make(map[int64]bool), limiter: map[string]loginWindow{}, watchers: map[chan string]struct{}{}, legacyKeys: map[string]legacyEntry{}, legacySalt: token()}
	a.musicBrainz = external.NewMusicBrainz(cfg.MusicBrainzContact)
	a.listenBrainz = external.NewListenBrainz(cfg.ListenBrainzContact)
	a.artworkSlots = make(chan struct{}, 2)
	if err := a.initialize(ctx, data); err != nil {
		a.Close()
		return nil, err
	}
	if a.cfg.SetupKey == "" {
		var empty bool
		if err := a.db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT 1 FROM users)").Scan(&empty); err != nil {
			a.Close()
			return nil, err
		}
		if empty {
			a.autoSetupKey = token()
			a.cfg.SetupKey = a.autoSetupKey
		}
	}
	return a, nil
}

// SetupURL returns the first-run link for the local server operator.
func (a *App) SetupURL() string {
	if a.autoSetupKey == "" {
		return ""
	}
	_, port, err := net.SplitHostPort(a.cfg.Address)
	if err != nil {
		return ""
	}
	u := url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", port),
		Path: "/admin/", Fragment: "setup=" + a.autoSetupKey}
	return u.String()
}

func (a *App) Close() error {
	if a.stopWorkers != nil {
		a.stopWorkers()
		a.workers.Wait()
	}
	for _, lib := range a.librarySnapshot() {
		lib.root.Close()
	}
	return a.db.Close()
}

func (a *App) initialize(ctx context.Context, data string) error {
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch version {
	case 0:
		if _, err := tx.ExecContext(ctx, schema); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "PRAGMA user_version = 1"); err != nil {
			return err
		}
	case 1:
	default:
		return fmt.Errorf("unsupported database schema version %d", version)
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS managed_libraries (library_id INTEGER PRIMARY KEY REFERENCES libraries(id))"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO settings VALUES ('server_id', ?) ON CONFLICT DO NOTHING", token()); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT value FROM settings WHERE key='server_id'").Scan(&a.id); err != nil {
		return err
	}
	for _, path := range a.cfg.Roots {
		path, err = filepath.Abs(path)
		if err != nil {
			return err
		}
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		if overlaps(data, path) {
			return errors.New("music libraries and server data must use disjoint directories")
		}
		for _, registered := range a.libraries {
			if overlaps(registered.root.Name(), path) {
				return errors.New("configured libraries cannot overlap")
			}
		}
		var item library
		err := tx.QueryRowContext(ctx, "SELECT id,name FROM libraries WHERE root=?", path).Scan(&item.ID, &item.Name)
		if errors.Is(err, sql.ErrNoRows) {
			item.Name = filepath.Base(path)
			if !safeSegment(item.Name) {
				item.Name = "Music"
			}
			for n := 2; ; n++ {
				var taken int
				if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM libraries WHERE name=? COLLATE NOCASE)", item.Name).Scan(&taken); err != nil {
					return err
				}
				if taken == 0 {
					break
				}
				item.Name = fmt.Sprintf("Music %d", n)
			}
			if err = tx.QueryRowContext(ctx, "INSERT INTO libraries(name,root) VALUES(?,?) RETURNING id", item.Name, path).Scan(&item.ID); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		item.root, err = os.OpenRoot(path)
		if err != nil {
			return err
		}
		a.libraries[item.ID] = item
	}
	if a.cfg.LibraryParent != "" {
		parent, err := filepath.Abs(a.cfg.LibraryParent)
		if err != nil {
			return err
		}
		parent, err = filepath.EvalSymlinks(parent)
		if err != nil {
			return err
		}
		if overlaps(parent, data) {
			return errors.New("library parent and server data must use disjoint directories")
		}
		parentRoot, err := os.OpenRoot(parent)
		if err != nil {
			return err
		}
		parentRoot.Close()
		a.libraryParent = parent
		if err := a.loadManagedLibraries(ctx, tx); err != nil {
			return err
		}
	}
	_, active := a.activeLibraries()
	if _, err := tx.ExecContext(ctx, "UPDATE tracks SET available=0 WHERE library_id NOT IN "+active+" OR ?", len(a.libraries) == 0); err != nil {
		return err
	}
	return tx.Commit()
}

func overlaps(first, second string) bool {
	in := func(root, target string) bool {
		relative, err := filepath.Rel(root, target)
		return err == nil && filepath.IsLocal(relative) && relative != ".."
	}
	return in(first, second) || in(second, first)
}

func token() string {
	var secret [32]byte
	rand.Read(secret[:])
	return hex.EncodeToString(secret[:])
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	jsonResponse(w, status, map[string]string{"error": msg})
}

func (a *App) failure(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, os.ErrNotExist) {
		jsonError(w, 404, "resource not found")
		return
	}
	a.log.Error("request failed", "kind", fmt.Sprintf("%T", err))
	jsonError(w, 500, "internal error")
}
