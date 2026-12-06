package compat

import (
	"crypto/sha256"
	"fmt"
	"math/rand/v2"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const pageSize = 100

type artistGroup struct {
	id, name string
	albums   int
}

type albumGroup struct {
	id, title, artist, artistID string
	library, cover, duration    int64
	year, songs                 int
	genres                      map[string]bool
	created                     time.Time
}

type genreGroup struct {
	songs  int
	albums int
}

type catalogue struct {
	artists      map[string]*artistGroup
	albums       map[string]*albumGroup
	genres       map[string]*genreGroup
	lastModified time.Time
}

func groupID(prefix, name string) string {
	hash := sha256.Sum256([]byte(name))
	return fmt.Sprintf("%s-%x", prefix, hash[:16])
}

func artistName(t Track) string {
	if t.Artist == "" {
		return "Unknown Artist"
	}
	return t.Artist
}

func albumArtist(t Track) string {
	if t.AlbumArtist == "" {
		return artistName(t)
	}
	return t.AlbumArtist
}

func albumName(t Track) string {
	if t.Album == "" {
		return "Unknown Album"
	}
	return t.Album
}

func artistID(name string) string { return groupID("ar", name) }

func albumID(t Track) string {
	// Library scope keeps distinct copies on separate mounts independently visible.
	return groupID("al", fmt.Sprintf("%d\x00%s\x00%s\x00%d", t.LibraryID, albumArtist(t), albumName(t), t.Year))
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func song(t Track, element string) responseNode {
	ext := strings.ToLower(strings.TrimPrefix(path.Ext(strings.ReplaceAll(t.Path, "\\", "/")), "."))
	if ext == "" {
		ext = strings.ToLower(strings.TrimPrefix(t.Format, "."))
	}
	a := fields{"id": strconv.FormatInt(t.ID, 10), "parent": albumID(t), "isDir": false,
		"title": t.Title, "album": albumName(t), "artist": artistName(t), "albumId": albumID(t), "artistId": artistID(artistName(t)),
		"isVideo": false, "type": "music", "mediaType": "song",
	}
	if t.Genre != "" {
		a["genre"] = t.Genre
	}
	if relative := strings.ReplaceAll(t.Path, "\\", "/"); relative != "" &&
		!strings.Contains(relative, ":") && !path.IsAbs(relative) &&
		path.Clean(relative) == relative && relative != ".." && !strings.HasPrefix(relative, "../") {
		a["path"] = relative
	}
	if ext != "" {
		a["suffix"], a["contentType"] = ext, audioContentType(ext)
	}
	if t.Size > 0 {
		a["size"] = t.Size
	}
	if t.DurationMS > 0 {
		a["duration"] = t.DurationMS / 1000
	}
	if t.Bitrate > 0 {
		a["bitRate"] = t.Bitrate
	}
	if t.TrackNo > 0 {
		a["track"] = t.TrackNo
	}
	if t.Disc > 0 {
		a["discNumber"] = t.Disc
	}
	if t.Year > 0 {
		a["year"] = t.Year
	}
	if t.BitDepth > 0 {
		a["bitDepth"] = t.BitDepth
	}
	if t.SampleRate > 0 {
		a["samplingRate"] = t.SampleRate
	}
	if t.Channels > 0 {
		a["channelCount"] = t.Channels
	}
	if t.CoverArt {
		a["coverArt"] = strconv.FormatInt(t.ID, 10)
	}
	if !t.Created.IsZero() {
		a["created"] = formatTime(t.Created)
	}
	return node(element, a)
}

func audioContentType(ext string) string {
	switch ext {
	case "mp3":
		return "audio/mpeg"
	case "flac":
		return "audio/flac"
	case "m4a", "mp4", "alac":
		return "audio/mp4"
	case "ogg", "oga", "opus":
		return "audio/ogg"
	case "wav":
		return "audio/wav"
	case "aif", "aiff":
		return "audio/aiff"
	case "aac":
		return "audio/aac"
	case "wavpack", "wv":
		return "audio/wavpack"
	case "ape":
		return "audio/ape"
	case "dsf":
		return "audio/dsf"
	case "dff":
		return "audio/dff"
	default:
		return "application/octet-stream"
	}
}

func (a *albumGroup) wire(element string, legacy bool) responseNode {
	f := fields{"id": a.id, "artist": a.artist, "artistId": a.artistID, "songCount": a.songs, "duration": a.duration / 1000}
	if legacy {
		f["title"], f["album"], f["parent"], f["isDir"] = a.title, a.title, a.artistID, true
	} else {
		f["name"] = a.title
	}
	if a.year > 0 {
		f["year"] = a.year
	}
	if a.cover > 0 {
		f["coverArt"] = strconv.FormatInt(a.cover, 10)
	}
	if !a.created.IsZero() {
		f["created"] = formatTime(a.created)
	}
	for _, genre := range orderedKeys(a.genres) {
		f["genre"] = genre
		break
	}
	return node(element, f)
}

func (a *artistGroup) wire(element string) responseNode {
	return node(element, fields{"id": a.id, "name": a.name, "albumCount": a.albums})
}

func (q request) eachTrack(query string, folder int64, visit func(Track) bool) error {
	if walk := q.backend.WalkTracks; walk != nil {
		return walk(q.ctx, q.user, query, func(t Track) bool {
			return (folder != 0 && t.LibraryID != folder) || visit(t)
		})
	}
	return q.eachPagedTrack(query, folder, visit)
}

func (q request) eachPagedTrack(query string, folder int64, visit func(Track) bool) error {
	if q.backend.Tracks == nil {
		return errUnsupported
	}
	for offset := 0; ; offset += pageSize {
		if err := q.ctx.Err(); err != nil {
			return err
		}
		tracks, err := q.backend.Tracks(q.ctx, q.user, query, pageSize, offset)
		if err != nil {
			return err
		}
		for _, t := range tracks {
			if (folder == 0 || t.LibraryID == folder) && !visit(t) {
				return nil
			}
		}
		if len(tracks) < pageSize {
			return nil
		}
	}
}

func (q request) catalogue(query string, folder int64) (catalogue, error) {
	c := catalogue{artists: map[string]*artistGroup{}, albums: map[string]*albumGroup{}, genres: map[string]*genreGroup{}}
	err := q.eachTrack(query, folder, func(t Track) bool {
		if t.Created.After(c.lastModified) {
			c.lastModified = t.Created
		}
		for _, name := range []string{artistName(t), albumArtist(t)} {
			id := artistID(name)
			if c.artists[id] == nil {
				c.artists[id] = &artistGroup{id: id, name: name}
			}
		}
		id, artID := albumID(t), artistID(albumArtist(t))
		a := c.albums[id]
		if a == nil {
			a = &albumGroup{id: id, title: albumName(t), artist: albumArtist(t), artistID: artID, library: t.LibraryID, year: t.Year, genres: map[string]bool{}}
			c.albums[id] = a
			c.artists[artID].albums++
		}
		a.songs++
		a.duration += t.DurationMS
		if t.Created.After(a.created) {
			a.created = t.Created
		}
		if t.CoverArt && (a.cover == 0 || t.ID < a.cover) {
			a.cover = t.ID
		}
		if t.Genre != "" {
			g := c.genres[t.Genre]
			if g == nil {
				g = &genreGroup{}
				c.genres[t.Genre] = g
			}
			g.songs++
			if !a.genres[t.Genre] {
				g.albums++
				a.genres[t.Genre] = true
			}
		}
		return true
	})
	return c, err
}

func (q request) musicFolders() (responseNode, error) {
	if q.backend.Libraries == nil {
		return responseNode{}, errUnsupported
	}
	libraries, err := q.backend.Libraries(q.ctx, q.user)
	if err != nil {
		return responseNode{}, err
	}
	body := node("musicFolders", nil)
	body.groups["musicFolder"] = nil
	for _, library := range libraries {
		body.groups["musicFolder"] = append(body.groups["musicFolder"], node("musicFolder", fields{"id": library.ID, "name": library.Name}))
	}
	return body, nil
}

func intParam(values url.Values, key string, fallback, min, max int) (int, error) {
	if !values.Has(key) {
		return fallback, nil
	}
	value, err := strconv.Atoi(values.Get(key))
	if err != nil || value < min || value > max {
		return 0, errParameter
	}
	return value, nil
}

func (q request) filteredTracks(query string, folder int64, offset, size int, include func(Track) bool, random bool) ([]Track, error) {
	result := make([]Track, 0, size)
	if size == 0 {
		return result, nil
	}
	seen := 0
	err := q.eachTrack(query, folder, func(t Track) bool {
		if !include(t) {
			return true
		}
		seen++
		if seen <= offset {
			return true
		}
		if len(result) < size {
			result = append(result, t)
		} else if random {
			if n := rand.IntN(seen - offset); n < size {
				result[n] = t
			}
		}
		return random || len(result) < size
	})
	if random {
		rand.Shuffle(len(result), func(i, j int) { result[i], result[j] = result[j], result[i] })
	}
	return result, err
}

func (q request) browse(name string) (responseNode, error) {
	folder, err := intParam(q.values, "musicFolderId", 0, 1, 1<<31-1)
	if err != nil {
		return responseNode{}, err
	}
	qry := ""
	switch name {
	case "getRandomSongs", "getSongsByGenre":
		return q.songList(name, int64(folder))
	case "search2", "search3":
		if !q.values.Has("query") {
			return responseNode{}, errParameter
		}
		qry = q.values.Get("query")
		if len(qry) > 1024 {
			return responseNode{}, errParameter
		}
		if q.values.Get("artistCount") == "0" && q.values.Get("albumCount") == "0" {
			return q.search(name, catalogue{}, qry, int64(folder))
		}
	}
	c, err := q.catalogue(qry, int64(folder))
	if err != nil {
		return responseNode{}, err
	}
	switch name {
	case "getArtists", "getIndexes":
		return indexes(name, c), nil
	case "getArtist", "getAlbum", "getMusicDirectory":
		return q.collection(name, c)
	case "getAlbumList", "getAlbumList2":
		return q.albumList(name, c)
	case "getGenres":
		body := node("genres", nil)
		body.groups["genre"] = nil
		for _, name := range orderedKeys(c.genres) {
			genre := c.genres[name]
			body.groups["genre"] = append(body.groups["genre"], textNode("genre", fields{"songCount": genre.songs, "albumCount": genre.albums}, name))
		}
		return body, nil
	case "getArtistInfo2":
		return q.artistInfo(c)
	default:
		return q.search(name, c, qry, int64(folder))
	}
}

func orderedArtists(c catalogue) []*artistGroup {
	artists := make([]*artistGroup, 0, len(c.artists))
	for _, artist := range c.artists {
		artists = append(artists, artist)
	}
	sort.Slice(artists, func(i, j int) bool {
		a, b := strings.ToLower(artists[i].name), strings.ToLower(artists[j].name)
		if a == b {
			return artists[i].id < artists[j].id
		}
		return a < b
	})
	return artists
}

func orderedAlbums(c catalogue) []*albumGroup {
	albums := make([]*albumGroup, 0, len(c.albums))
	for _, album := range c.albums {
		albums = append(albums, album)
	}
	sort.Slice(albums, func(i, j int) bool {
		a, b := strings.ToLower(albums[i].title), strings.ToLower(albums[j].title)
		if a == b {
			return albums[i].id < albums[j].id
		}
		return a < b
	})
	return albums
}

func indexes(name string, c catalogue) responseNode {
	resultName := "artists"
	attrs := fields{"ignoredArticles": ""}
	if name == "getIndexes" {
		resultName = "indexes"
		var stamp int64
		if !c.lastModified.IsZero() {
			stamp = c.lastModified.UnixMilli()
		}
		attrs["lastModified"] = stamp
	}
	body := node(resultName, attrs)
	body.groups["index"] = nil
	buckets := map[string][]responseNode{}
	for _, artist := range orderedArtists(c) {
		letter := "#"
		for _, r := range artist.name {
			if unicode.IsLetter(r) {
				letter = string(unicode.ToUpper(r))
			}
			break
		}
		buckets[letter] = append(buckets[letter], artist.wire("artist"))
	}
	for _, letter := range orderedKeys(buckets) {
		index := node("index", fields{"name": letter})
		index.groups["artist"] = buckets[letter]
		body.groups["index"] = append(body.groups["index"], index)
	}
	return body
}

func (q request) collection(name string, c catalogue) (responseNode, error) {
	id := q.values.Get("id")
	if id == "" {
		return responseNode{}, errParameter
	}
	if artist := c.artists[id]; artist != nil && name != "getAlbum" {
		body := artist.wire("artist")
		element := "album"
		if name == "getMusicDirectory" {
			body = node("directory", fields{"id": id, "name": artist.name})
			element = "child"
		}
		body.groups[element] = nil
		for _, album := range orderedAlbums(c) {
			if album.artistID == id {
				body.groups[element] = append(body.groups[element], album.wire(element, element == "child"))
			}
		}
		return body, nil
	}
	album := c.albums[id]
	if album == nil || name == "getArtist" {
		return responseNode{}, errNotFound
	}
	body := album.wire("album", false)
	element := "song"
	if name == "getMusicDirectory" {
		body = node("directory", fields{"id": id, "name": album.title, "parent": album.artistID})
		element = "child"
	}
	tracks, err := q.filteredTracks("", album.library, 0, album.songs, func(t Track) bool { return albumID(t) == id }, false)
	if err != nil {
		return responseNode{}, err
	}
	sort.SliceStable(tracks, func(i, j int) bool {
		if tracks[i].Disc != tracks[j].Disc {
			return tracks[i].Disc < tracks[j].Disc
		}
		if tracks[i].TrackNo != tracks[j].TrackNo {
			return tracks[i].TrackNo < tracks[j].TrackNo
		}
		return tracks[i].ID < tracks[j].ID
	})
	body.groups[element] = songs(tracks, element)
	return body, nil
}

func songs(tracks []Track, element string) []responseNode {
	rows := make([]responseNode, 0, len(tracks))
	for _, track := range tracks {
		rows = append(rows, song(track, element))
	}
	return rows
}

func section[T any](list []T, offset, size int) []T {
	if offset >= len(list) {
		return nil
	}
	return list[offset : offset+min(size, len(list)-offset)]
}

func (q request) search(name string, c catalogue, query string, folder int64) (responseNode, error) {
	body := node("searchResult"+strings.TrimPrefix(name, "search"), nil)
	for _, element := range []string{"artist", "album", "song"} {
		count, err := intParam(q.values, element+"Count", 20, 0, 500)
		if err != nil {
			return responseNode{}, err
		}
		offset, err := intParam(q.values, element+"Offset", 0, 0, 1<<31-1)
		if err != nil {
			return responseNode{}, err
		}
		body.groups[element] = nil
		switch element {
		case "artist":
			for _, a := range section(orderedArtists(c), offset, count) {
				body.groups[element] = append(body.groups[element], a.wire(element))
			}
		case "album":
			for _, a := range section(orderedAlbums(c), offset, count) {
				body.groups[element] = append(body.groups[element], a.wire(element, name == "search2"))
			}
		case "song":
			if count == 0 {
				continue
			}
			var tracks []Track
			if folder == 0 && q.backend.Tracks != nil {
				tracks, err = q.backend.Tracks(q.ctx, q.user, query, count, offset)
			} else {
				tracks, err = q.filteredTracks(query, folder, offset, count, func(Track) bool { return true }, false)
			}
			if err != nil {
				return responseNode{}, err
			}
			body.groups[element] = songs(tracks, element)
		}
	}
	return body, nil
}

func (q request) songList(name string, folder int64) (responseNode, error) {
	random := name == "getRandomSongs"
	label, param := "songsByGenre", "count"
	if random {
		label, param = "randomSongs", "size"
	}
	size, err := intParam(q.values, param, 10, 1, 500)
	if err != nil {
		return responseNode{}, err
	}
	offset, err := intParam(q.values, "offset", 0, 0, 1<<31-1)
	if err != nil {
		return responseNode{}, err
	}
	from, err := intParam(q.values, "fromYear", 0, 0, 9999)
	if err != nil {
		return responseNode{}, err
	}
	to, err := intParam(q.values, "toYear", 9999, 0, 9999)
	if err != nil {
		return responseNode{}, err
	}
	genre := q.values.Get("genre")
	if !random && genre == "" {
		return responseNode{}, errParameter
	}
	tracks, err := q.filteredTracks("", folder, offset, size, func(t Track) bool {
		return (genre == "" || strings.EqualFold(t.Genre, genre)) && t.Year >= from && t.Year <= to
	}, random)
	if err != nil {
		return responseNode{}, err
	}
	body := node(label, nil)
	body.groups["song"] = songs(tracks, "song")
	return body, nil
}
