// Package catalog keeps the list of valid search paths from imot.bg's category
// sitemaps, so units in the config can be checked before we crawl them.
package catalog

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/c0re-dump/property-crawler/store"
)

// MaxAge is how old the stored catalog may get before it is downloaded again.
const MaxAge = 7 * 24 * time.Hour

var sitemaps = []string{
	"/sitemap/sitemap-prodazhbi.xml.gz",
	"/sitemap/sitemap-naemi.xml.gz",
}

var reLoc = regexp.MustCompile(`<loc>\s*([^<]+?)\s*</loc>`)

type Fetcher interface {
	GetMaybeGzip(ctx context.Context, url string) ([]byte, error)
}

// Refresh downloads both category sitemaps and replaces the stored catalog.
func Refresh(ctx context.Context, f Fetcher, s *store.Store) (int, error) {
	var paths []string
	seen := map[string]bool{}
	for _, u := range sitemaps {
		body, err := f.GetMaybeGzip(ctx, u)
		if err != nil {
			return 0, fmt.Errorf("catalog: %s: %w", u, err)
		}
		for _, p := range parseSitemap(body) {
			if !seen[p] {
				seen[p] = true
				paths = append(paths, p)
			}
		}
	}
	if len(paths) < 1000 {
		return 0, fmt.Errorf("catalog: only %d paths found; not replacing the stored catalog", len(paths))
	}
	return len(paths), s.ReplaceCatalog(ctx, paths, time.Now())
}

// parseSitemap turns ".../obiavi/prodazhbi/grad-sofiya/tsentar/tristaen" URLs
// into "prodazhbi/grad-sofiya/tsentar/tristaen" paths.
func parseSitemap(xml []byte) []string {
	var out []string
	for _, m := range reLoc.FindAllSubmatch(xml, -1) {
		u := string(m[1])
		if i := strings.Index(u, "/obiavi/"); i >= 0 {
			out = append(out, strings.TrimSuffix(u[i+len("/obiavi/"):], "/"))
		}
	}
	return out
}

// Path is how a unit appears in the catalog.
func Path(k store.UnitKey) string {
	return k.Deal + "/" + k.Region + "/" + k.Neighbourhood + "/" + k.Type
}

// EnsureFresh refreshes the catalog if it is missing or older than MaxAge.
// It reports whether a usable catalog is available afterwards.
func EnsureFresh(ctx context.Context, f Fetcher, s *store.Store) (bool, error) {
	at, err := s.CatalogFetchedAt(ctx)
	if err != nil {
		return false, err
	}
	if at != nil && time.Since(*at) < MaxAge {
		return true, nil
	}
	if _, err := Refresh(ctx, f, s); err != nil {
		return at != nil, err // an old catalog is still usable
	}
	return true, nil
}

// Unknown returns the units that are not valid imot.bg searches.
func Unknown(ctx context.Context, s *store.Store, units []store.UnitKey) ([]store.UnitKey, error) {
	paths := make([]string, len(units))
	byPath := map[string]store.UnitKey{}
	for i, u := range units {
		paths[i] = Path(u)
		byPath[paths[i]] = u
	}
	missing, err := s.MissingFromCatalog(ctx, paths)
	if err != nil {
		return nil, err
	}
	out := make([]store.UnitKey, len(missing))
	for i, p := range missing {
		out[i] = byPath[p]
	}
	return out, nil
}
