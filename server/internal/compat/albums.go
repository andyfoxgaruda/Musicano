package compat

import (
	"cmp"
	"database/sql"
	"errors"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
)

type albumActivity struct {
	rating, played, count, starred int64
}

func (q request) albumList(name string, c catalogue) (responseNode, error) {
	size, err := intParam(q.values, "size", 10, 1, 500)
	if err != nil {
		return responseNode{}, err
	}
	offset, err := intParam(q.values, "offset", 0, 0, 1<<31-1)
	if err != nil {
		return responseNode{}, err
	}
	albums := orderedAlbums(c)
	kind := q.values.Get("type")
	switch kind {
	case "alphabeticalByName":
	case "alphabeticalByArtist":
		sort.SliceStable(albums, func(i, j int) bool { return strings.ToLower(albums[i].artist) < strings.ToLower(albums[j].artist) })
	case "newest":
		sort.SliceStable(albums, func(i, j int) bool { return albums[i].created.After(albums[j].created) })
	case "random":
		rand.Shuffle(len(albums), func(i, j int) { albums[i], albums[j] = albums[j], albums[i] })
	case "byGenre":
		genre := q.values.Get("genre")
		if genre == "" {
			return responseNode{}, errParameter
		}
		filtered := albums[:0]
		for _, album := range albums {
			for g := range album.genres {
				if strings.EqualFold(g, genre) {
					filtered = append(filtered, album)
					break
				}
			}
		}
		albums = filtered
	case "byYear":
		if !q.values.Has("fromYear") || !q.values.Has("toYear") {
			return responseNode{}, errParameter
		}
		from, err := intParam(q.values, "fromYear", 0, 0, 9999)
		if err != nil {
			return responseNode{}, err
		}
		to, err := intParam(q.values, "toYear", 0, 0, 9999)
		if err != nil {
			return responseNode{}, err
		}
		filtered := albums[:0]
		for _, album := range albums {
			if album.year >= min(from, to) && album.year <= max(from, to) {
				filtered = append(filtered, album)
			}
		}
		albums = filtered
		direction := 1
		if from > to {
			direction = -1
		}
		sort.SliceStable(albums, func(i, j int) bool { return cmp.Compare(albums[i].year, albums[j].year)*direction < 0 })
	case "starred", "frequent", "recent", "highest":
		rank, err := q.albumRanks(kind)
		if err != nil {
			return responseNode{}, err
		}
		filtered := albums[:0]
		for _, album := range albums {
			if rank[album.id] != 0 {
				filtered = append(filtered, album)
			}
		}
		albums = filtered
		sort.SliceStable(albums, func(i, j int) bool { return rank[albums[i].id] > rank[albums[j].id] })
	default:
		return responseNode{}, errParameter
	}
	body := node("albumList"+strings.TrimPrefix(name, "getAlbumList"), nil)
	body.groups["album"] = nil
	for _, a := range section(albums, offset, size) {
		body.groups["album"] = append(body.groups["album"], a.wire("album", name == "getAlbumList"))
	}
	return body, nil
}

func (q request) albumRanks(kind string) (map[string]int64, error) {
	if q.backend.DB == nil {
		return nil, errUnsupported
	}
	rank := map[string]int64{}
	statements := map[string]string{
		"starred":  "SELECT entity_id,created_at FROM compat_starred WHERE user_id=? AND kind='album'",
		"highest":  "SELECT entity_id,rating FROM compat_ratings WHERE user_id=?",
		"frequent": "SELECT track_id,count(*) FROM listening_events WHERE user_id=? AND kind='complete' GROUP BY track_id",
		"recent":   "SELECT track_id,max(created_at) FROM listening_events WHERE user_id=? AND kind='complete' GROUP BY track_id",
	}
	rows, err := q.backend.DB.QueryContext(q.ctx, statements[kind], q.user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var value int64
		var id string
		if err := rows.Scan(&id, &value); err != nil {
			return nil, err
		}
		rank[id] = value
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if kind == "starred" {
		return rank, nil
	}
	albums := map[string]int64{}
	for id, value := range rank {
		if strings.HasPrefix(id, "al-") {
			albums[id] = max(albums[id], value)
			continue
		}
		t, err := q.find(id)
		if errors.Is(err, errNotFound) || errors.Is(err, errParameter) {
			continue
		}
		if err != nil {
			return nil, err
		}
		id = albumID(t)
		if kind == "frequent" {
			albums[id] += value
		} else {
			albums[id] = max(albums[id], value)
		}
	}
	return albums, rows.Err()
}

func (q request) artistInfo(c catalogue) (responseNode, error) {
	id := q.values.Get("id")
	artist := c.artists[id]
	if artist == nil {
		if album := c.albums[id]; album != nil {
			artist = c.artists[album.artistID]
		} else {
			t, err := q.find(id)
			if err != nil {
				return responseNode{}, err
			}
			artist = c.artists[artistID(artistName(t))]
		}
	}
	if artist == nil {
		return responseNode{}, errNotFound
	}
	count, err := intParam(q.values, "count", 20, 0, 500)
	if err != nil {
		return responseNode{}, err
	}
	genres := map[string]bool{}
	for _, a := range c.albums {
		if a.artistID != artist.id {
			continue
		}
		for g := range a.genres {
			genres[g] = true
		}
	}
	rank := map[string]int{}
	for _, a := range c.albums {
		if a.artistID == artist.id {
			continue
		}
		for g := range a.genres {
			if genres[g] {
				rank[a.artistID]++
			}
		}
	}
	artists := orderedArtists(c)
	sort.SliceStable(artists, func(i, j int) bool { return rank[artists[i].id] > rank[artists[j].id] })
	body := node("artistInfo2", nil)
	body.groups["similarArtist"] = nil
	for _, related := range section(artists, 0, count) {
		if rank[related.id] > 0 {
			body.groups["similarArtist"] = append(body.groups["similarArtist"], related.wire("similarArtist"))
		}
	}
	return body, nil
}

func (q request) songDetails(t Track) (responseNode, error) {
	result := song(t, "song")
	if q.backend.DB == nil {
		return result, nil
	}
	var starred, played, count, rating int64
	err := q.backend.DB.QueryRowContext(q.ctx, `SELECT
		COALESCE((SELECT created_at FROM track_favourites WHERE user_id=? AND track_id=?),0),
		COALESCE((SELECT rating FROM compat_ratings WHERE user_id=? AND entity_id=?),0),
		COALESCE(max(created_at),0),count(*)
		FROM listening_events WHERE user_id=? AND track_id=? AND kind='complete'`,
		q.user, t.ID, q.user, strconv.FormatInt(t.ID, 10), q.user, t.ID).Scan(&starred, &rating, &played, &count)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return responseNode{}, err
	}
	if starred > 0 {
		result.fields["starred"] = epoch(starred)
	}
	if rating > 0 {
		result.fields["userRating"] = rating
	}
	if played > 0 {
		result.fields["played"], result.fields["playCount"] = epoch(played), count
	}
	return result, nil
}
