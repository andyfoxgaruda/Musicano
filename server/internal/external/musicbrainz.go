package external

import (
	"context"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var musicBrainzLimit requestLimit

type MusicBrainz struct {
	client *publicClient
}

type ArtistCredit struct {
	MBID string `json:"mbid,omitempty"`
	Name string `json:"name"`
	Join string `json:"join_phrase,omitempty"`
}

type Release struct {
	MBID  string `json:"mbid"`
	Title string `json:"title"`
	Date  string `json:"date,omitempty"`
}

type Recording struct {
	MBID       string         `json:"mbid"`
	Title      string         `json:"title"`
	Artists    []ArtistCredit `json:"artists"`
	DurationMS int            `json:"duration_ms,omitempty"`
	Releases   []Release      `json:"releases"`
}

func NewMusicBrainz(contact string) *MusicBrainz {
	return &MusicBrainz{client: newPublicClient(contact, &musicBrainzLimit)}
}

func (m *MusicBrainz) Enabled() bool { return m != nil && m.client.enabled() }

type searchResults struct {
	Recordings []struct {
		ID      string `json:"id"`
		Title   string `json:"title"`
		Length  int    `json:"length"`
		Credits []struct {
			Name   string `json:"name"`
			Join   string `json:"joinphrase"`
			Artist struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"artist"`
		} `json:"artist-credit"`
		Releases []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
			Date  string `json:"date"`
		} `json:"releases"`
	} `json:"recordings"`
}

const luceneSpecials = `+-&|!(){}[]^"~*?:\/`

func literalSearch(query string) string {
	var escaped strings.Builder
	escaped.Grow(len(query))
	for _, r := range query {
		if strings.ContainsRune(luceneSpecials, r) {
			escaped.WriteByte('\\')
		}
		escaped.WriteRune(r)
	}
	return escaped.String()
}

// Search looks up public recording metadata. Result identifiers belong to
// MusicBrainz and are not Musicano playback identifiers.
func (m *MusicBrainz) Search(ctx context.Context, q string, limit, offset int) ([]Recording, error) {
	if !m.Enabled() {
		return nil, ErrDisabled
	}
	q = strings.TrimSpace(q)
	if q == "" || len(q) > 512 || !utf8.ValidString(q) || strings.IndexFunc(q, unicode.IsControl) >= 0 ||
		limit < 1 || limit > 100 || offset < 0 || offset > 10000 {
		return nil, ErrInvalid
	}
	query := url.Values{
		"query":  {literalSearch(q)},
		"fmt":    {"json"},
		"dismax": {"true"},
		"limit":  {strconv.Itoa(limit)},
		"offset": {strconv.Itoa(offset)},
	}
	endpoint := url.URL{Scheme: "https", Host: "musicbrainz.org", Path: "/ws/2/recording", RawQuery: query.Encode()}
	var response searchResults
	if err := m.client.getJSON(ctx, endpoint, &response); err != nil {
		return nil, err
	}
	tracks := make([]Recording, 0, min(limit, len(response.Recordings)))
	for _, row := range response.Recordings {
		if !validMBID(row.ID) || strings.TrimSpace(row.Title) == "" {
			continue
		}
		track := Recording{
			MBID: strings.ToLower(row.ID), Title: row.Title, DurationMS: max(0, row.Length),
			Artists: make([]ArtistCredit, 0, min(24, len(row.Credits))), Releases: make([]Release, 0, min(24, len(row.Releases))),
		}
		for _, credit := range row.Credits {
			name := credit.Name
			if name == "" {
				name = credit.Artist.Name
			}
			if name != "" {
				id := ""
				if validMBID(credit.Artist.ID) {
					id = strings.ToLower(credit.Artist.ID)
				}
				track.Artists = append(track.Artists, ArtistCredit{MBID: id, Name: name, Join: credit.Join})
			}
			if len(track.Artists) >= 24 {
				break
			}
		}
		for _, release := range row.Releases {
			if validMBID(release.ID) && release.Title != "" {
				track.Releases = append(track.Releases, Release{MBID: strings.ToLower(release.ID), Title: release.Title, Date: release.Date})
			}
			if len(track.Releases) >= 24 {
				break
			}
		}
		tracks = append(tracks, track)
		if len(tracks) >= limit {
			break
		}
	}
	return tracks, nil
}
