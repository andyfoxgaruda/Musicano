// Package external provides opt-in, read-only clients for public music metadata.
package external

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	ErrDisabled    = errors.New("external service is disabled")
	ErrInvalid     = errors.New("invalid external search parameters")
	ErrRateLimited = errors.New("external service rate limit reached")
	ErrUpstream    = errors.New("external service unavailable")
)

const maxBody = 2 << 20

type requestLimit struct {
	mu       sync.Mutex
	next     time.Time
	inFlight bool
}

func (l *requestLimit) acquire(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.inFlight || now.Before(l.next) {
		return false
	}
	l.inFlight, l.next = true, now.Add(time.Second)
	return true
}

func (l *requestLimit) release() {
	l.mu.Lock()
	l.inFlight = false
	l.mu.Unlock()
}

type publicClient struct {
	client    *http.Client
	userAgent string
	limit     *requestLimit
}

func newPublicClient(contact string, limit *requestLimit) *publicClient {
	contact = strings.TrimSpace(contact)
	var agent string
	if validContact(contact) {
		agent = "Musicano/0.1.0 ( " + contact + " )"
	}
	return &publicClient{
		client: &http.Client{
			Timeout: 8 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
			Transport: &http.Transport{
				DialContext:            (&net.Dialer{Timeout: 3 * time.Second}).DialContext,
				TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
				TLSHandshakeTimeout:    3 * time.Second,
				ResponseHeaderTimeout:  4 * time.Second,
				MaxResponseHeaderBytes: 16 << 10,
				MaxIdleConns:           2,
				IdleConnTimeout:        60 * time.Second,
				ForceAttemptHTTP2:      true,
			},
		},
		userAgent: agent,
		limit:     limit,
	}
}

func validContact(value string) bool {
	if len(value) < 5 || len(value) > 250 {
		return false
	}
	for _, r := range value {
		if r <= ' ' || r >= 127 || r == '(' || r == ')' {
			return false
		}
	}
	if email, err := mail.ParseAddress(value); err == nil && email.Address == value {
		return true
	}
	parsed, err := url.ParseRequestURI(value)
	return err == nil && parsed.Scheme == "https" && parsed.Hostname() != "" && parsed.User == nil
}

func (p *publicClient) enabled() bool { return p != nil && p.userAgent != "" }

func (p *publicClient) getJSON(ctx context.Context, target url.URL, destination any) error {
	if !p.enabled() {
		return ErrDisabled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !p.limit.acquire(time.Now()) {
		return ErrRateLimited
	}
	defer p.limit.release()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return ErrUpstream
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", p.userAgent)
	response, err := p.client.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// Client errors include the URL and search text. Keep those private.
		return ErrUpstream
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		return ErrRateLimited
	}
	if response.StatusCode != http.StatusOK {
		return ErrUpstream
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" || response.ContentLength > maxBody {
		return ErrUpstream
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil || len(body) > maxBody || json.Unmarshal(body, destination) != nil {
		return ErrUpstream
	}
	return nil
}

func validMBID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, c := range value {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}
