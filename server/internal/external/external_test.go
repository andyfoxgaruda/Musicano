package external

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	testSeed    = "8a49dba0-253a-4535-b87f-78bb035336ce"
	testTrack   = "f3bba4cd-8018-468b-902e-bc8f029593e5"
	testContact = "music-admin@example.net"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

func response(status int, content string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}},
		Body: io.NopCloser(strings.NewReader(content)), ContentLength: -1}
}

func testClient(transport fakeTransport) *publicClient {
	client := newPublicClient(testContact, &requestLimit{})
	client.client.Transport = transport
	return client
}

func TestMusicBrainzSearchEncodesPlainQueryAndMapsCredits(t *testing.T) {
	calls := 0
	m := &MusicBrainz{client: testClient(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "musicbrainz.org" || r.URL.Path != "/ws/2/recording" {
			t.Fatalf("unexpected endpoint %s %s", r.Method, r.URL)
		}
		q := r.URL.Query()
		if q.Get("query") != `Música \(drums\) \& \?` || q.Get("offset") != "3" || q.Get("limit") != "2" || q.Get("fmt") != "json" || q.Get("dismax") != "true" {
			t.Fatalf("unexpected query %v", q)
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || !strings.Contains(r.UserAgent(), testContact) {
			t.Fatalf("unexpected request headers %+v", r.Header)
		}
		return response(200, `{"recordings":[{"id":"`+testTrack+`","title":"A ✦","length":50000,
"artist-credit":[{"name":"M","joinphrase":" feat. ","artist":{"id":"`+testTrack+`","name":"Canonical name"}},
{"artist":{"name":"Guest"}}],"releases":[{"id":"`+testSeed+`","title":"Edition A","date":"2024"}]},
{"id":"invalid","title":"B"}]}`), nil
	})}
	tracks, err := m.Search(t.Context(), "Música (drums) & ?", 2, 3)
	if err != nil || len(tracks) != 1 {
		t.Fatalf("unexpected result: %+v, %v", tracks, err)
	}
	if row := tracks[0]; row.MBID != testTrack || row.DurationMS != 50000 || row.Title != "A ✦" ||
		len(row.Artists) != 2 || row.Artists[0].Name != "M" || row.Artists[1].Name != "Guest" ||
		len(row.Releases) != 1 || row.Releases[0].Title != "Edition A" {
		t.Fatalf("incorrectly mapped recording %+v", row)
	}
	if _, err := m.Search(t.Context(), "music", 2, 3); !errors.Is(err, ErrRateLimited) || calls != 1 {
		t.Fatalf("second request wasn't rate limited: %v, calls %d", err, calls)
	}
	if NewMusicBrainz(testContact).client.limit != NewMusicBrainz(testContact).client.limit {
		t.Fatal("MusicBrainz quota must be process-wide")
	}
}

func TestListenBrainzSimilarSendsOnlyOneRecordingIdentifier(t *testing.T) {
	l := &ListenBrainz{client: testClient(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Scheme != "https" || r.URL.Host != "labs.api.listenbrainz.org" ||
			r.URL.Path != "/similar-recordings/json" || len(q) != 2 || q.Get("recording_mbids") != testSeed || q.Get("algorithm") != similarAlgorithm ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		return response(200, `[ {"recording_mbid":"`+testSeed+`","recording_name":"Seed","score":null},
{"recording_mbid":"`+testTrack+`","recording_name":"Example","artist_credit_name":"Band",
"score":350,"reference_mbid":"`+testSeed+`"} ]`), nil
	})}
	if _, err := l.Similar(t.Context(), testSeed+","+testTrack, 3); !errors.Is(err, ErrInvalid) {
		t.Fatalf("accepted multiple seed ids: %v", err)
	}
	tracks, err := l.Similar(t.Context(), strings.ToUpper(testSeed), 3)
	if err != nil || len(tracks) != 1 || tracks[0].MBID != testTrack || tracks[0].Score != 350 {
		t.Fatalf("unexpected result: %+v, %v", tracks, err)
	}
}

func TestOutboundRequestsRejectRedirectsAndOversizedResponses(t *testing.T) {
	calls := 0
	redirect := &MusicBrainz{client: testClient(func(*http.Request) (*http.Response, error) {
		calls++
		r := response(http.StatusFound, "private details")
		r.Header.Set("Location", "http://127.0.0.1/secret")
		return r, nil
	})}
	if _, err := redirect.Search(t.Context(), "private text", 10, 0); !errors.Is(err, ErrUpstream) || calls != 1 {
		t.Fatalf("redirect handling: %v, requests %d", err, calls)
	}
	oversize := &MusicBrainz{client: testClient(func(*http.Request) (*http.Response, error) {
		return response(200, strings.Repeat(" ", maxBody)+`{"recordings":[]}`), nil
	})}
	if _, err := oversize.Search(t.Context(), "test", 1, 0); !errors.Is(err, ErrUpstream) {
		t.Fatalf("size bound: %v", err)
	}
}

func TestProviderOptInValidationAndCanceledContext(t *testing.T) {
	for _, invalid := range []string{"", "text only", "bad@example.net\nHijack:1", "https://user:pass@example.net"} {
		if c := NewMusicBrainz(invalid); c.Enabled() {
			t.Errorf("enabled using invalid contact %q", invalid)
		}
	}
	if !NewListenBrainz("https://example.net/contact").Enabled() {
		t.Fatal("valid HTTPS contact didn't enable ListenBrainz")
	}
	if _, err := NewMusicBrainz("").Search(t.Context(), "test", 25, 0); !errors.Is(err, ErrDisabled) {
		t.Fatalf("opt-in: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	panicTransport := fakeTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("outbound request should not have started")
		return nil, nil
	})
	m := &MusicBrainz{client: testClient(panicTransport)}
	if _, err := m.Search(ctx, "test", 25, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("context: %v", err)
	}
	if _, err := m.Search(t.Context(), "test", 101, 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("limit: %v", err)
	}
}

func TestLimitBoundsTimeAndConcurrency(t *testing.T) {
	var l requestLimit
	now := time.Unix(10, 0)
	if !l.acquire(now) || l.acquire(now.Add(2*time.Second)) {
		t.Fatal("another upstream request was admitted while one was running")
	}
	l.release()
	if l.acquire(now.Add(999*time.Millisecond)) || !l.acquire(now.Add(time.Second)) {
		t.Fatal("rate limiter starts must be at least one second apart")
	}
}
