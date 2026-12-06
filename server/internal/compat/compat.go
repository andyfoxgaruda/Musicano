// Package compat exposes Musicano to Subsonic clients.
package compat

import (
	"context"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Track struct {
	ID, LibraryID, DurationMS, Size                              int64
	Title, Artist, AlbumArtist, Album, Genre, Format, Path       string
	TrackNo, Disc, Year, Bitrate, BitDepth, SampleRate, Channels int
	CoverArt                                                     bool
	Created                                                      time.Time
}

type Library struct {
	ID   int64
	Name string
}

type Backend struct {
	DB            *sql.DB
	Authenticate  func(*http.Request) (userID int64, admin bool)
	Tracks        func(context.Context, int64, string, int, int) ([]Track, error)
	WalkTracks    func(context.Context, int64, string, func(Track) bool) error
	Find          func(context.Context, int64, int64) (Track, error)
	Stream        func(http.ResponseWriter, *http.Request, int64, int64, bool)
	Libraries     func(context.Context, int64) ([]Library, error)
	Artwork       func(http.ResponseWriter, *http.Request, int64, int64)
	Lyrics        func(context.Context, int64, int64) (string, error)
	Scan          func()
	ScanStatus    func() any
	ServerVersion string
}

type fields map[string]any

// responseNode describes both the nested JSON wire format and the XML format
// where scalar fields are generally attributes and collections repeat elements.
type responseNode struct {
	name     string
	fields   fields
	groups   map[string][]responseNode
	singular map[string]responseNode
	text     *string
}

func node(name string, attrs fields) responseNode {
	return responseNode{name: name, fields: attrs, groups: map[string][]responseNode{}, singular: map[string]responseNode{}}
}

func textNode(name string, attrs fields, text string) responseNode {
	n := node(name, attrs)
	n.text = &text
	return n
}

func (n responseNode) MarshalJSON() ([]byte, error) {
	values := make(fields)
	for key, value := range n.fields {
		values[key] = value
	}
	for key, group := range n.groups {
		if group == nil {
			group = []responseNode{}
		}
		values[key] = group
	}
	for key, value := range n.singular {
		values[key] = value
	}
	if n.text != nil {
		values["value"] = *n.text
	}
	return json.Marshal(values)
}

func (n responseNode) MarshalXML(enc *xml.Encoder, el xml.StartElement) error {
	el.Name.Local = n.name
	if n.name == "subsonic-response" {
		el.Attr = append(el.Attr, xml.Attr{Name: xml.Name{Local: "xmlns"}, Value: "http://subsonic.org/restapi"})
	}
	for _, key := range orderedKeys(n.fields) {
		el.Attr = append(el.Attr, xml.Attr{Name: xml.Name{Local: key}, Value: fmt.Sprint(n.fields[key])})
	}
	if err := enc.EncodeToken(el); err != nil {
		return err
	}
	if n.text != nil {
		if err := enc.EncodeToken(xml.CharData(*n.text)); err != nil {
			return err
		}
	}
	for _, key := range orderedKeys(n.singular) {
		if err := enc.Encode(n.singular[key]); err != nil {
			return err
		}
	}
	for _, key := range orderedKeys(n.groups) {
		for _, entry := range n.groups[key] {
			if err := enc.Encode(entry); err != nil {
				return err
			}
		}
	}
	return enc.EncodeToken(el.End())
}

func orderedKeys[T any](values map[string]T) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type apiError struct {
	code    int
	message string
}

func (e apiError) Error() string { return e.message }

var (
	errParameter    = apiError{10, "Missing or invalid parameter."}
	errUnauthorized = apiError{40, "Wrong username or password."}
	errForbidden    = apiError{50, "User is not authorized for the given operation."}
	errNotFound     = apiError{70, "The requested data was not found."}
	errUnsupported  = apiError{0, "This operation is not supported."}
	callbackName    = regexp.MustCompile(`^[a-zA-Z_$][a-zA-Z0-9_$]*(\.[a-zA-Z_$][a-zA-Z0-9_$]*)*$`)
)

type request struct {
	backend Backend
	ctx     context.Context
	values  url.Values
	user    int64
	admin   bool
}

func (b Backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, HEAD, POST")
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		b.respond(w, "", "", "", responseNode{}, errParameter)
		return
	}
	format, callback := r.Form.Get("f"), r.Form.Get("callback")
	if format != "" && format != "xml" && format != "json" && (format != "jsonp" || !callbackName.MatchString(callback)) {
		b.respond(w, "", "", "", responseNode{}, errParameter)
		return
	}
	name := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/rest/"), ".view")
	if name == "getOpenSubsonicExtensions" {
		b.extensions(w, format, callback)
		return
	}
	if writesState(name) && (r.Method == http.MethodHead || r.Header.Get("Sec-Fetch-Site") == "cross-site") {
		b.respond(w, format, callback, "", responseNode{}, errForbidden)
		return
	}
	req := request{backend: b, ctx: r.Context(), values: r.Form}
	if b.Authenticate != nil {
		req.user, req.admin = b.Authenticate(r)
	}
	if req.user == 0 {
		b.respond(w, format, callback, "", responseNode{}, errUnauthorized)
		return
	}
	if name == "stream" || name == "download" || name == "getCoverArt" {
		if err := req.media(w, r, name); err != nil {
			b.respond(w, format, callback, "", responseNode{}, err)
		}
		return
	}
	body, err := req.dispatch(name)
	b.respond(w, format, callback, body.name, body, err)
}

func writesState(name string) bool {
	switch name {
	case "startScan", "star", "unstar", "setRating", "scrobble", "savePlayQueue",
		"createPlaylist", "updatePlaylist", "deletePlaylist":
		return true
	default:
		return false
	}
}

func (b Backend) envelope(err error) responseNode {
	version := b.ServerVersion
	if version == "" {
		version = "0.1.0-dev"
	}
	root := node("subsonic-response", fields{
		"status": "ok", "version": "1.16.1", "type": "Musicano", "serverVersion": version, "openSubsonic": true,
	})
	if err != nil {
		root.fields["status"] = "failed"
		protocolError := apiError{0, "The server could not complete the request."}
		errors.As(err, &protocolError)
		root.singular["error"] = node("error", fields{"code": protocolError.code, "message": protocolError.message})
	}
	return root
}

func (b Backend) respond(w http.ResponseWriter, format, callback, name string, body responseNode, err error) {
	root := b.envelope(err)
	if name == "" && err == nil {
		for key, group := range body.groups {
			root.groups[key] = group
		}
	} else if name != "" && err == nil {
		root.singular[name] = body
	}
	writeResponse(w, format, callback, root)
}

func writeResponse(w http.ResponseWriter, format, callback string, root responseNode) {
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	switch format {
	case "json", "jsonp":
		data, err := json.Marshal(map[string]responseNode{root.name: root})
		if err != nil {
			http.Error(w, "Response unavailable", http.StatusInternalServerError)
			return
		}
		if format == "jsonp" {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			_, _ = fmt.Fprintf(w, "%s(%s);", callback, data)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(data)
	default:
		data, err := xml.Marshal(root)
		if err != nil {
			http.Error(w, "Response unavailable", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		_, _ = w.Write(append([]byte(xml.Header), data...))
	}
}

func (b Backend) extensions(w http.ResponseWriter, format, callback string) {
	root := b.envelope(nil)
	if format == "json" || format == "jsonp" {
		extensions := []responseNode{node("openSubsonicExtension", fields{"name": "formPost", "versions": []int{1}})}
		if b.Lyrics != nil {
			extensions = append(extensions, node("openSubsonicExtension", fields{"name": "songLyrics", "versions": []int{1}}))
		}
		if b.DB != nil {
			extensions = append(extensions, node("openSubsonicExtension", fields{"name": "sonicSimilarity", "versions": []int{1}}))
		}
		root.groups["openSubsonicExtensions"] = extensions
	}
	writeResponse(w, format, callback, root)
}

func (q request) dispatch(name string) (responseNode, error) {
	switch name {
	case "ping":
		return responseNode{}, nil
	case "getLicense":
		return node("license", fields{"valid": true}), nil
	case "getSong":
		track, err := q.find(q.values.Get("id"))
		if err != nil {
			return responseNode{}, err
		}
		return q.songDetails(track)
	case "getMusicFolders":
		return q.musicFolders()
	case "getArtists", "getIndexes", "getArtist", "getAlbum", "getMusicDirectory", "getAlbumList", "getAlbumList2", "getGenres", "getSongsByGenre", "getRandomSongs", "search2", "search3", "getArtistInfo2":
		return q.browse(name)
	case "getLyrics", "getLyricsBySongId":
		return q.lyrics(name)
	case "getSimilarSongs2", "getSonicSimilarTracks", "findSonicPath":
		return q.sonic(name)
	case "getPlaylists", "getPlaylist", "createPlaylist", "updatePlaylist", "deletePlaylist":
		return q.playlists(name)
	case "star", "unstar", "getStarred", "getStarred2", "setRating", "scrobble", "getNowPlaying", "getPlayQueue", "savePlayQueue":
		return q.userState(name)
	case "startScan", "getScanStatus":
		return q.scan(name)
	default:
		return responseNode{}, errUnsupported
	}
}

func (q request) media(w http.ResponseWriter, r *http.Request, name string) error {
	if name == "getCoverArt" && q.backend.Artwork != nil {
		rawID := q.values.Get("id")
		if strings.HasPrefix(rawID, "al-") || strings.HasPrefix(rawID, "ar-") {
			catalog, err := q.catalogue("", 0)
			if err != nil {
				return err
			}
			for _, album := range catalog.albums {
				if (album.id == rawID || album.artistID == rawID) && album.cover != 0 {
					q.backend.Artwork(w, r, q.user, album.cover)
					return nil
				}
			}
			return errNotFound
		}
		track, err := q.find(rawID)
		if err != nil {
			return err
		}
		if !track.CoverArt {
			return errNotFound
		}
		q.backend.Artwork(w, r, q.user, track.ID)
		return nil
	}
	if name == "getCoverArt" || q.backend.Stream == nil {
		return errUnsupported
	}
	track, err := q.find(q.values.Get("id"))
	if err != nil {
		return err
	}
	q.backend.Stream(w, r, q.user, track.ID, name == "download")
	return nil
}

func (q request) find(raw string) (Track, error) {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 1 {
		return Track{}, errParameter
	}
	if q.backend.Find == nil {
		return Track{}, errUnsupported
	}
	track, err := q.backend.Find(q.ctx, q.user, id)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && track.ID == 0) {
		return Track{}, errNotFound
	}
	return track, err
}

func (q request) scan(name string) (responseNode, error) {
	if !q.admin {
		return responseNode{}, errForbidden
	}
	if q.backend.ScanStatus == nil {
		return responseNode{}, errUnsupported
	}
	if name == "startScan" {
		if q.backend.Scan == nil {
			return responseNode{}, errUnsupported
		}
		q.backend.Scan()
	}
	data, err := json.Marshal(q.backend.ScanStatus())
	if err != nil {
		return responseNode{}, err
	}
	var status fields
	if err := json.Unmarshal(data, &status); err != nil {
		return responseNode{}, err
	}
	scanning, _ := status["scanning"].(bool)
	if running, ok := status["running"].(bool); ok {
		scanning = running
	}
	var count float64
	for _, field := range []string{"count", "processed", "scanned", "seen"} {
		if value, ok := status[field].(float64); ok {
			count = value
			break
		}
	}
	return node("scanStatus", fields{"scanning": scanning, "count": int64(count)}), nil
}
