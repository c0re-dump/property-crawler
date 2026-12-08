// Package config reads config.toml.
package config

import (
	"fmt"
	"os"
	"regexp"
	"time"

	"github.com/BurntSushi/toml"
)

type Config struct {
	DatabaseURL string   `toml:"database_url"` // may be overridden by $DATABASE_URL
	Listen      string   `toml:"listen"`       // API address, e.g. ":8080"
	Imot        Imot     `toml:"imot"`
	Schedule    Schedule `toml:"schedule"`
	Enricher    Enricher `toml:"enricher"`
	Units       []Unit   `toml:"unit"`
}

type Imot struct {
	RequestDelay Duration `toml:"request_delay"` // pause between any two requests to imot.bg
	Proxy        string   `toml:"proxy"`         // optional HTTP proxy, e.g. the home tunnel
	UserAgent    string   `toml:"user_agent"`    // optional
	BaseURL      string   `toml:"base_url"`      // only for tests; leave empty
}

type Schedule struct {
	Timezone   string   `toml:"timezone"`    // for full_at, e.g. "Europe/Sofia"
	FullAt     []string `toml:"full_at"`     // local times for full sweeps, e.g. ["06:00"]
	QuickEvery Duration `toml:"quick_every"` // e.g. "45m"
	RetryAfter Duration `toml:"retry_after"` // wait before retrying a failed full sweep
}

type Enricher struct {
	Enabled     bool `toml:"enabled"`
	BatchSize   int  `toml:"batch_size"`   // ad pages fetched before checking whether a sweep is due
	MaxAttempts int  `toml:"max_attempts"` // give up on an ad page after this many failures
}

// Unit is one thing we track, written with imot.bg's Latin slugs.
type Unit struct {
	Deal          string `toml:"deal"`          // "prodazhbi" (sale) or "naemi" (rent)
	Region        string `toml:"region"`        // "grad-sofiya"
	Neighbourhood string `toml:"neighbourhood"` // "tsentar"
	Type          string `toml:"type"`          // "tristaen"
}

func (u Unit) String() string {
	return u.Deal + "/" + u.Region + "/" + u.Neighbourhood + "/" + u.Type
}

// Duration lets TOML values like "45m" or "1.5s" be read as time.Duration.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	d.Duration = v
	return err
}

func Load(path string) (*Config, error) {
	c := &Config{
		Listen: ":8080",
		Imot:   Imot{RequestDelay: Duration{1500 * time.Millisecond}},
		Schedule: Schedule{
			Timezone:   "Europe/Sofia",
			FullAt:     []string{"06:00"},
			QuickEvery: Duration{45 * time.Minute},
			RetryAfter: Duration{30 * time.Minute},
		},
		Enricher: Enricher{Enabled: true, BatchSize: 10, MaxAttempts: 3},
	}
	if _, err := toml.DecodeFile(path, c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if v := os.Getenv("DATABASE_URL"); v != "" {
		c.DatabaseURL = v
	}
	return c, c.validate()
}

var (
	reSlug = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	reHHMM = regexp.MustCompile(`^([01]\d|2[0-3]):[0-5]\d$`)
)

func (c *Config) validate() error {
	if c.DatabaseURL == "" {
		return fmt.Errorf("config: database_url is empty (set it or $DATABASE_URL)")
	}
	if c.Imot.RequestDelay.Duration < 500*time.Millisecond && c.Imot.BaseURL == "" {
		return fmt.Errorf("config: imot.request_delay must be at least 500ms")
	}
	if _, err := time.LoadLocation(c.Schedule.Timezone); err != nil {
		return fmt.Errorf("config: schedule.timezone: %w", err)
	}
	for _, t := range c.Schedule.FullAt {
		if !reHHMM.MatchString(t) {
			return fmt.Errorf("config: schedule.full_at: %q is not HH:MM", t)
		}
	}
	if c.Schedule.QuickEvery.Duration < 10*time.Minute {
		return fmt.Errorf("config: schedule.quick_every must be at least 10m")
	}
	seen := map[Unit]bool{}
	for i, u := range c.Units {
		if u.Deal != "prodazhbi" && u.Deal != "naemi" {
			return fmt.Errorf("config: unit %d: deal must be \"prodazhbi\" or \"naemi\", got %q", i+1, u.Deal)
		}
		for name, v := range map[string]string{"region": u.Region, "neighbourhood": u.Neighbourhood, "type": u.Type} {
			if !reSlug.MatchString(v) {
				return fmt.Errorf("config: unit %d: %s %q must be a Latin slug like \"tsentar\"", i+1, name, v)
			}
		}
		if seen[u] {
			return fmt.Errorf("config: unit %s is listed twice", u)
		}
		seen[u] = true
	}
	return nil
}
