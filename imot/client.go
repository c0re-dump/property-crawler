// Package imot is the only code that talks to www.imot.bg. It knows how to
// build search URLs, fetch pages politely and turn their HTML into Go structs.
// It knows nothing about the database.
package imot

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/text/encoding/charmap"
)

const (
	BaseURL          = "https://www.imot.bg"
	DefaultUserAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	maxAttempts      = 3
)

var (
	// ErrBlocked means Cloudflare refused or challenged the request. Retrying
	// right away won't help; the caller should back off for a long time.
	ErrBlocked = errors.New("imot.bg: request blocked by Cloudflare")
	// ErrNotFound means the page doesn't exist (e.g. an ad that was taken down).
	ErrNotFound = errors.New("imot.bg: page not found")
)

type Options struct {
	BaseURL   string        // only for tests: serve "www.imot.bg" from somewhere else
	Delay     time.Duration // minimum time between two requests
	Proxy     string        // optional HTTP proxy URL, e.g. the home tunnel
	UserAgent string
	Timeout   time.Duration
	Log       *slog.Logger
}

// Client fetches pages from imot.bg. It is safe for concurrent use; all callers
// (crawler and enricher) share one Client so the request rate stays bounded.
type Client struct {
	base  string
	http  *http.Client
	delay time.Duration
	ua    string
	log   *slog.Logger

	mu   sync.Mutex
	next time.Time // earliest time the next request may start
}

func NewClient(o Options) (*Client, error) {
	if o.UserAgent == "" {
		o.UserAgent = DefaultUserAgent
	}
	if o.BaseURL == "" {
		o.BaseURL = BaseURL
	}
	if o.Timeout == 0 {
		o.Timeout = 60 * time.Second
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if o.Proxy != "" {
		pu, err := url.Parse(o.Proxy)
		if err != nil {
			return nil, fmt.Errorf("imot: bad proxy URL: %w", err)
		}
		tr.Proxy = http.ProxyURL(pu)
	}
	return &Client{
		base:  strings.TrimSuffix(o.BaseURL, "/"),
		http:  &http.Client{Transport: tr, Timeout: o.Timeout},
		delay: o.Delay,
		ua:    o.UserAgent,
		log:   o.Log,
	}, nil
}

// wait blocks until this caller may send a request.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	start := c.next
	if start.Before(now) {
		start = now
	}
	c.next = start.Add(c.delay)
	c.mu.Unlock()

	t := time.NewTimer(time.Until(start))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// get fetches a URL and returns the raw body, with retries on network errors,
// 429 and 5xx. 404 → ErrNotFound, Cloudflare block → ErrBlocked.
func (c *Client) get(ctx context.Context, u string) ([]byte, error) {
	return c.fetch(ctx, u, nil)
}

// fetch is get, or a form POST if form is set.
func (c *Client) fetch(ctx context.Context, u string, form url.Values) ([]byte, error) {
	u = c.resolve(u)
	var lastErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 {
			backoff := time.Duration(attempt*attempt) * 5 * time.Second // 20s, 45s
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		body, status, err := c.do(ctx, u, form)
		switch {
		case err != nil:
			lastErr = err
		case isCloudflareBlock(status, body):
			return nil, ErrBlocked
		case status == http.StatusOK:
			return body, nil
		case status == http.StatusNotFound || status == http.StatusGone:
			return nil, ErrNotFound
		case status == http.StatusTooManyRequests || status >= 500:
			lastErr = fmt.Errorf("imot: HTTP %d", status)
		default:
			return nil, fmt.Errorf("imot: HTTP %d for %s", status, u)
		}
		c.log.Warn("imot request failed, will retry", "url", u, "attempt", attempt, "err", lastErr)
	}
	return nil, fmt.Errorf("imot: giving up on %s: %w", u, lastErr)
}

// resolve turns a site path ("/sitemap/...") into a full URL and, when tests
// point the client elsewhere, rewrites www.imot.bg URLs to that address.
func (c *Client) resolve(u string) string {
	switch {
	case strings.HasPrefix(u, "/"):
		return c.base + u
	case c.base != BaseURL && strings.HasPrefix(u, BaseURL):
		return c.base + strings.TrimPrefix(u, BaseURL)
	}
	return u
}

func (c *Client) do(ctx context.Context, u string, form url.Values) ([]byte, int, error) {
	method, send := http.MethodGet, io.Reader(nil)
	if form != nil {
		method, send = http.MethodPost, strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, u, send)
	if err != nil {
		return nil, 0, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "bg,en;q=0.8")

	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	c.log.Debug("imot "+method, "url", u, "status", resp.StatusCode, "bytes", len(body), "took", time.Since(start))
	return body, resp.StatusCode, nil
}

func isCloudflareBlock(status int, body []byte) bool {
	if status != http.StatusForbidden && status != http.StatusServiceUnavailable {
		return false
	}
	head := body
	if len(head) > 20000 {
		head = head[:20000]
	}
	return bytes.Contains(head, []byte("cf-error-details")) ||
		bytes.Contains(head, []byte("Attention Required! | Cloudflare")) ||
		bytes.Contains(head, []byte("Just a moment..."))
}

// getHTML fetches an HTML page (served as windows-1251) and parses it.
func (c *Client) getHTML(ctx context.Context, u string) (*goquery.Document, error) {
	body, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	return parseHTML(body)
}

// parseHTML decodes a windows-1251 page and parses it into a document.
func parseHTML(cp1251 []byte) (*goquery.Document, error) {
	utf8, err := charmap.Windows1251.NewDecoder().Bytes(cp1251)
	if err != nil {
		return nil, fmt.Errorf("imot: decoding cp1251: %w", err)
	}
	return goquery.NewDocumentFromReader(bytes.NewReader(utf8))
}

// GetMaybeGzip fetches a URL and transparently un-gzips it (used for sitemaps).
func (c *Client) GetMaybeGzip(ctx context.Context, u string) ([]byte, error) {
	body, err := c.get(ctx, u)
	if err != nil {
		return nil, err
	}
	if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		defer zr.Close()
		return io.ReadAll(io.LimitReader(zr, 200<<20))
	}
	return body, nil
}
