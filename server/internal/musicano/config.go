package musicano

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Address, Name, Data, SetupKey, FFprobe, FFmpeg   string
	LibraryParent, PublicURL                         string
	MusicBrainzContact, ListenBrainzContact          string
	Roots                                            []string
	ScanOnStart, Watch, Writable, WebDAV, LegacyAuth bool
	Interval                                         time.Duration
	UploadLimit                                      int64
}

func FromEnv() (Config, error) {
	cfg := Config{
		Address:             net.JoinHostPort(env("MUSICANO_LISTEN_HOST", "127.0.0.1"), env("MUSICANO_PORT", "4747")),
		Name:                env("MUSICANO_NAME", "Musicano"),
		Data:                env("MUSICANO_DATA_PATH", "./data"),
		SetupKey:            os.Getenv("MUSICANO_SETUP_KEY"),
		LibraryParent:       os.Getenv("MUSICANO_LIBRARY_PARENT"),
		PublicURL:           strings.TrimRight(os.Getenv("MUSICANO_PUBLIC_URL"), "/"),
		FFprobe:             env("MUSICANO_FFPROBE", "ffprobe"),
		FFmpeg:              env("MUSICANO_FFMPEG", "ffmpeg"),
		MusicBrainzContact:  os.Getenv("MUSICANO_MUSICBRAINZ_CONTACT"),
		ListenBrainzContact: os.Getenv("MUSICANO_LISTENBRAINZ_CONTACT"),
		Roots:               filepath.SplitList(env("MUSICANO_MUSIC_PATH", "./music")),
		UploadLimit:         2 << 30,
	}
	for key, field := range map[string]*bool{
		"MUSICANO_SCAN_ON_START": &cfg.ScanOnStart, "MUSICANO_WATCH_FILES": &cfg.Watch,
		"MUSICANO_WRITE_FILES": &cfg.Writable, "MUSICANO_WEBDAV": &cfg.WebDAV,
		"MUSICANO_LEGACY_PASSWORD_AUTH": &cfg.LegacyAuth,
	} {
		fallback := "false"
		if field == &cfg.ScanOnStart || field == &cfg.Watch {
			fallback = "true"
		}
		value, err := strconv.ParseBool(env(key, fallback))
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", key, err)
		}
		*field = value
	}
	interval, err := time.ParseDuration(env("MUSICANO_SCAN_INTERVAL", "6h"))
	if err != nil || interval <= 0 {
		return Config{}, fmt.Errorf("MUSICANO_SCAN_INTERVAL must be a positive duration")
	}
	cfg.Interval = interval
	for _, root := range cfg.Roots {
		if strings.TrimSpace(root) == "" {
			return Config{}, fmt.Errorf("empty music library path")
		}
	}
	if cfg.FFmpeg == "off" {
		cfg.FFmpeg = ""
	}
	if cfg.FFprobe == "off" {
		cfg.FFprobe = ""
	}
	if cfg.PublicURL != "" {
		u, err := url.Parse(cfg.PublicURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
			return Config{}, fmt.Errorf("MUSICANO_PUBLIC_URL must be an HTTPS server URL")
		}
	}
	return cfg, nil
}

func env(key, fallback string) string {
	if value, ok := os.LookupEnv(key); ok {
		return value
	}
	return fallback
}
