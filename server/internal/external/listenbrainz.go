package external

import (
	"context"
	"net/url"
	"strings"
)

var listenBrainzLimit requestLimit

// The public dataset provides collaborative scores for this algorithm. These
// are population-level signals for a recording identifier.
const similarAlgorithm = "session_based_days_7500_session_300_contribution_5_threshold_15_limit_50_skip_30_top_n_listeners_1000"

type ListenBrainz struct {
	client *publicClient
}

type SimilarRecording struct {
	Recording
	Score float64 `json:"score"`
}

func NewListenBrainz(contact string) *ListenBrainz {
	return &ListenBrainz{client: newPublicClient(contact, &listenBrainzLimit)}
}

func (l *ListenBrainz) Enabled() bool { return l != nil && l.client.enabled() }

// Similar looks up recommendations for one explicitly supplied public MusicBrainz
// recording ID. The request sends no users, accounts, or listening events.
func (l *ListenBrainz) Similar(ctx context.Context, mbid string, limit int) ([]SimilarRecording, error) {
	if !l.Enabled() {
		return nil, ErrDisabled
	}
	if !validMBID(mbid) || limit < 1 || limit > 100 {
		return nil, ErrInvalid
	}
	mbid = strings.ToLower(mbid)
	q := url.Values{"recording_mbids": {mbid}, "algorithm": {similarAlgorithm}}
	endpoint := url.URL{Scheme: "https", Host: "labs.api.listenbrainz.org", Path: "/similar-recordings/json", RawQuery: q.Encode()}
	var items []struct {
		ID          string   `json:"recording_mbid"`
		Title       string   `json:"recording_name"`
		Credit      string   `json:"artist_credit_name"`
		Release     string   `json:"release_mbid"`
		ReleaseName string   `json:"release_name"`
		Reference   string   `json:"reference_mbid"`
		Score       *float64 `json:"score"`
	}
	if err := l.client.getJSON(ctx, endpoint, &items); err != nil {
		return nil, err
	}
	results := make([]SimilarRecording, 0, min(limit, len(items)))
	seen := map[string]bool{mbid: true}
	for _, row := range items {
		id := strings.ToLower(row.ID)
		if !validMBID(id) || seen[id] || !strings.EqualFold(row.Reference, mbid) || row.Score == nil || *row.Score <= 0 || row.Title == "" {
			continue
		}
		track := SimilarRecording{Recording: Recording{
			MBID: id, Title: row.Title, Artists: []ArtistCredit{}, Releases: []Release{},
		}, Score: *row.Score}
		if row.Credit != "" {
			track.Artists = append(track.Artists, ArtistCredit{Name: row.Credit})
		}
		if validMBID(row.Release) && row.ReleaseName != "" {
			track.Releases = append(track.Releases, Release{MBID: strings.ToLower(row.Release), Title: row.ReleaseName})
		}
		results = append(results, track)
		seen[id] = true
		if len(results) >= limit {
			break
		}
	}
	return results, nil
}
