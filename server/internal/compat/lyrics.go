package compat

import (
	"database/sql"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	lrcTimestamp = regexp.MustCompile(`^\[([0-9]{1,5}):([0-5][0-9])(?:[.:]([0-9]{1,3}))?\]`)
	lrcMetadata  = regexp.MustCompile(`^\[([a-zA-Z]+):([^\]]*)\]$`)
)

func parseLyrics(raw string, t Track) responseNode {
	attrs := fields{"displayArtist": artistName(t), "displayTitle": t.Title, "lang": "und", "synced": false}
	result := node("structuredLyrics", attrs)
	var timed, plain []responseNode
	for _, line := range strings.Split(strings.TrimPrefix(raw, "\uFEFF"), "\n") {
		line = strings.TrimRight(line, "\r")
		if match := lrcMetadata.FindStringSubmatch(line); match != nil {
			switch strings.ToLower(match[1]) {
			case "offset":
				if value, err := strconv.Atoi(strings.TrimSpace(match[2])); err == nil {
					attrs["offset"] = value
				}
			case "lang":
				if lang := strings.TrimSpace(match[2]); lang != "" {
					attrs["lang"] = lang
				}
			case "ar", "ti", "al", "by", "re", "ve", "length":
			default:
				plain = append(plain, textNode("line", nil, line))
			}
			continue
		}
		var timestamps []int
		for {
			match := lrcTimestamp.FindStringSubmatch(line)
			if match == nil {
				break
			}
			m, s := toInt(match[1]), toInt(match[2])
			fraction := match[3]
			ms := toInt((fraction + "000")[:3])
			timestamps = append(timestamps, (m*60+s)*1000+ms)
			line = line[len(match[0]):]
		}
		if len(timestamps) == 0 {
			plain = append(plain, textNode("line", nil, line))
		} else {
			for _, stamp := range timestamps {
				timed = append(timed, textNode("line", fields{"start": stamp}, line))
			}
		}
	}
	if len(timed) > 0 {
		attrs["synced"] = true
		sort.SliceStable(timed, func(i, j int) bool { return timed[i].fields["start"].(int) < timed[j].fields["start"].(int) })
		result.groups["line"] = timed
	} else {
		result.groups["line"] = plain
	}
	return result
}

func toInt(s string) int { v, _ := strconv.Atoi(s); return v }

func (q request) lyrics(name string) (responseNode, error) {
	if q.backend.Lyrics == nil {
		return responseNode{}, errUnsupported
	}
	if name == "getLyricsBySongId" {
		t, err := q.find(q.values.Get("id"))
		if err != nil {
			return responseNode{}, err
		}
		body := node("lyricsList", nil)
		body.groups["structuredLyrics"] = nil
		raw, err := q.backend.Lyrics(q.ctx, q.user, t.ID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return responseNode{}, err
		}
		if strings.TrimSpace(raw) != "" {
			body.groups["structuredLyrics"] = []responseNode{parseLyrics(raw, t)}
		}
		return body, nil
	}
	artist, title := q.values.Get("artist"), q.values.Get("title")
	if artist == "" && title == "" {
		return responseNode{}, errParameter
	}
	var output responseNode
	// Materialize one page before reading lyrics so the catalogue cursor never
	// holds a database connection while lyrics needs another one.
	err := q.eachPagedTrack(title, 0, func(t Track) bool {
		if (artist != "" && !strings.EqualFold(t.Artist, artist)) || (title != "" && !strings.EqualFold(t.Title, title)) {
			return true
		}
		raw, e := q.backend.Lyrics(q.ctx, q.user, t.ID)
		if e != nil || strings.TrimSpace(raw) == "" {
			return true
		}
		n := parseLyrics(raw, t)
		lines := make([]string, 0, len(n.groups["line"]))
		for _, row := range n.groups["line"] {
			lines = append(lines, *row.text)
		}
		output = textNode("lyrics", fields{"artist": artistName(t), "title": t.Title}, strings.Join(lines, "\n"))
		return false
	})
	if err != nil {
		return responseNode{}, err
	}
	if output.name == "" {
		return node("lyrics", nil), nil
	}
	return output, nil
}
