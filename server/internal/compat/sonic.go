package compat

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"

	"musicano/internal/discovery"
)

type vectorMatch struct {
	id     int64
	score  float64
	vector *discovery.Features
}

var errAnalysis = apiError{0, "Sonic analysis is unavailable for the requested song."}

func (q request) sonic(name string) (responseNode, error) {
	if name == "getSimilarSongs2" {
		return q.similarSongs()
	}
	if q.backend.DB == nil {
		return responseNode{}, errUnsupported
	}
	count, err := intParam(q.values, "count", 10, 1, 500)
	if err != nil {
		return responseNode{}, err
	}
	id := q.values.Get("id")
	if name == "findSonicPath" {
		id = q.values.Get("startSongId")
		count, err = intParam(q.values, "count", 25, 2, 100)
		if err != nil {
			return responseNode{}, err
		}
	}
	start, err := q.find(id)
	if err != nil {
		return responseNode{}, err
	}
	model, source, err := q.vector(start.ID, "")
	if err != nil {
		return responseNode{}, err
	}
	body := node("", nil)
	body.groups["sonicMatch"] = nil
	if name == "findSonicPath" {
		return q.sonicPath(body, start, model, source, count)
	}
	var top []vectorMatch
	err = q.eachVector(model, func(id int64, dest *discovery.Features) {
		if id == start.ID {
			return
		}
		score, valid := discovery.FeatureSimilarity(source, dest)
		if !valid {
			return
		}
		at := sort.Search(len(top), func(i int) bool { return top[i].score < score })
		if at == count {
			return
		}
		top = append(top, vectorMatch{})
		copy(top[at+1:], top[at:])
		top[at] = vectorMatch{id: id, score: score}
		if len(top) > count {
			top = top[:count]
		}
	})
	if err != nil {
		return responseNode{}, err
	}
	for _, match := range top {
		t, err := q.find(strconv.FormatInt(match.id, 10))
		if errors.Is(err, errNotFound) {
			continue
		}
		if err != nil {
			return responseNode{}, err
		}
		body.groups["sonicMatch"] = append(body.groups["sonicMatch"], matchNode(t, match.score))
	}
	return body, nil
}

func (q request) similarSongs() (responseNode, error) {
	info, err := q.catalogue("", 0)
	if err != nil {
		return responseNode{}, err
	}
	id := q.values.Get("id")
	candidates := map[string]bool{}
	if info.artists[id] == nil {
		t, err := q.find(id)
		if err != nil {
			return responseNode{}, err
		}
		id = artistID(artistName(t))
	}
	if info.artists[id] == nil {
		return responseNode{}, errNotFound
	}
	candidates[id] = true
	related, err := q.artistInfo(info)
	if err != nil {
		return responseNode{}, err
	}
	for _, match := range related.groups["similarArtist"] {
		candidates[match.fields["id"].(string)] = true
	}
	count, err := intParam(q.values, "count", 50, 0, 500)
	if err != nil {
		return responseNode{}, err
	}
	tracks, err := q.filteredTracks("", 0, 0, count, func(t Track) bool { return candidates[artistID(artistName(t))] || candidates[artistID(albumArtist(t))] }, true)
	if err != nil {
		return responseNode{}, err
	}
	body := node("similarSongs2", nil)
	body.groups["song"] = songs(tracks, "song")
	return body, nil
}

func (q request) vector(id int64, model string) (string, *discovery.Features, error) {
	var selected, raw string
	err := q.backend.DB.QueryRowContext(q.ctx, `SELECT a.model,a.vector FROM tracks t
		JOIN audio_analysis a ON a.digest=t.digest WHERE t.id=? AND t.available=1 AND a.state='ready'
		AND (?='' OR a.model=?) ORDER BY a.updated_at DESC LIMIT 1`, id, model, model).Scan(&selected, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, errAnalysis
	}
	if err != nil {
		return "", nil, err
	}
	v := decodeVector(raw)
	if v == nil {
		return "", nil, errAnalysis
	}
	return selected, v, nil
}

func (q request) eachVector(model string, visit func(int64, *discovery.Features)) error {
	rows, err := q.backend.DB.QueryContext(q.ctx, `SELECT t.id,a.vector FROM tracks t
		JOIN audio_analysis a ON a.digest=t.digest JOIN users u ON u.id=?
		WHERE t.available=1 AND a.model=? AND a.state='ready'
		AND (u.role='admin' OR EXISTS (SELECT 1 FROM library_permissions p WHERE p.user_id=u.id AND p.library_id=t.library_id))
		ORDER BY t.id`, q.user, model)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return err
		}
		if v := decodeVector(raw); v != nil {
			visit(id, v)
		}
	}
	return rows.Err()
}

func decodeVector(raw string) *discovery.Features {
	var v *discovery.Features
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil
	}
	return v
}

func matchNode(t Track, score float64) responseNode {
	n := node("sonicMatch", fields{"similarity": math.Round(score*10000) / 10000})
	n.singular["entry"] = song(t, "entry")
	return n
}

func (q request) sonicPath(body responseNode, start Track, model string, source *discovery.Features, count int) (responseNode, error) {
	end, err := q.find(q.values.Get("endSongId"))
	if err != nil {
		return responseNode{}, err
	}
	body.groups["sonicMatch"] = append(body.groups["sonicMatch"], matchNode(start, 1))
	if start.ID == end.ID {
		return body, nil
	}
	_, dest, err := q.vector(end.ID, model)
	if err != nil {
		return responseNode{}, err
	}
	direct, valid := discovery.FeatureSimilarity(source, dest)
	if !valid {
		return responseNode{}, errAnalysis
	}
	// Insert a bridge only when both transitions are closer than a direct jump.
	if count > 2 {
		var best vectorMatch
		err = q.eachVector(model, func(id int64, v *discovery.Features) {
			if id == start.ID || id == end.ID {
				return
			}
			left, okLeft := discovery.FeatureSimilarity(source, v)
			right, okRight := discovery.FeatureSimilarity(v, dest)
			floor := min(left, right)
			if okLeft && okRight && floor > direct+0.001 && floor > best.score {
				best = vectorMatch{id: id, score: floor, vector: v}
			}
		})
		if err != nil {
			return responseNode{}, err
		}
		if best.id != 0 {
			bridge, err := q.find(strconv.FormatInt(best.id, 10))
			if err != nil && !errors.Is(err, errNotFound) {
				return responseNode{}, err
			}
			if err == nil {
				left, _ := discovery.FeatureSimilarity(source, best.vector)
				body.groups["sonicMatch"] = append(body.groups["sonicMatch"], matchNode(bridge, left))
			}
		}
	}
	body.groups["sonicMatch"] = append(body.groups["sonicMatch"], matchNode(end, direct))
	return body, nil
}

func entityKind(id string) string {
	switch {
	case strings.HasPrefix(id, "al-"):
		return "album"
	case strings.HasPrefix(id, "ar-"):
		return "artist"
	default:
		return "song"
	}
}
