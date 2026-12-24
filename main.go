// Command property-crawler tracks imot.bg listings for configured units and
// serves them as a web page and a small JSON API.
//
//	property-crawler [-config config.toml] [-v] <command>
//
//	run                      migrate, then sweep on schedule and serve the web page and API (default)
//	migrate                  create/upgrade the database schema
//	sweep [-unit ID] [-kind quick|full]
//	                         run one sweep now for one unit (or all) and exit
//	enrich [-n 10]           fetch details for up to n ads and exit
//	catalog                  refresh the list of valid imot.bg searches and check the config
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // Europe/Sofia works even on hosts without tz data

	"github.com/c0re-dump/property-crawler/api"
	"github.com/c0re-dump/property-crawler/catalog"
	"github.com/c0re-dump/property-crawler/config"
	"github.com/c0re-dump/property-crawler/crawler"
	"github.com/c0re-dump/property-crawler/enricher"
	"github.com/c0re-dump/property-crawler/imot"
	"github.com/c0re-dump/property-crawler/scheduler"
	"github.com/c0re-dump/property-crawler/store"
	"github.com/c0re-dump/property-crawler/tracker"
	"github.com/c0re-dump/property-crawler/web"
)

func main() {
	configPath := flag.String("config", "config.toml", "path to the config file")
	verbose := flag.Bool("v", false, "debug logging (every request)")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: property-crawler [-config config.toml] [-v] run|migrate|sweep|enrich|catalog")
		flag.PrintDefaults()
	}
	flag.Parse()

	level := slog.LevelInfo
	if *verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cmd, args := "run", []string(nil)
	if flag.NArg() > 0 {
		cmd, args = flag.Arg(0), flag.Args()[1:]
	}
	if err := runCommand(ctx, cmd, args, *configPath, log); err != nil {
		log.Error(cmd+" failed", "err", err)
		os.Exit(1)
	}
}

// app holds everything wired together.
type app struct {
	cfg       *config.Config
	store     *store.Store
	client    *imot.Client
	units     []store.Unit
	scheduler *scheduler.Scheduler
	enricher  *enricher.Enricher
	location  *time.Location
	log       *slog.Logger
}

func runCommand(ctx context.Context, cmd string, args []string, configPath string, log *slog.Logger) error {
	switch cmd {
	case "run", "migrate", "sweep", "enrich", "catalog":
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
	a, err := setup(ctx, configPath, log)
	if err != nil {
		return err
	}
	defer a.store.Close()

	switch cmd {
	case "migrate":
		return nil // setup already migrated
	case "run":
		return a.run(ctx)
	case "sweep":
		return a.sweepOnce(ctx, args)
	case "enrich":
		fs := flag.NewFlagSet("enrich", flag.ExitOnError)
		n := fs.Int("n", 10, "how many ads")
		fs.Parse(args)
		done, err := a.enricher.EnrichBatch(ctx, *n)
		log.Info("enrich finished", "ads", done)
		return err
	case "catalog":
		n, err := catalog.Refresh(ctx, a.client, a.store)
		if err != nil {
			return err
		}
		log.Info("catalog refreshed", "paths", n)
		return a.checkUnits(ctx, true)
	}
	return nil
}

func setup(ctx context.Context, configPath string, log *slog.Logger) (*app, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, err
	}
	if err := st.Migrate(ctx); err != nil {
		st.Close()
		return nil, fmt.Errorf("migrating database: %w", err)
	}

	keys := make([]store.UnitKey, len(cfg.Units))
	for i, u := range cfg.Units {
		keys[i] = store.UnitKey{Deal: u.Deal, Region: u.Region, Neighbourhood: u.Neighbourhood, Type: u.Type}
	}
	units, err := st.SyncUnits(ctx, keys)
	if err != nil {
		st.Close()
		return nil, err
	}

	client, err := imot.NewClient(imot.Options{
		BaseURL:   cfg.Imot.BaseURL,
		Delay:     cfg.Imot.RequestDelay.Duration,
		Proxy:     cfg.Imot.Proxy,
		UserAgent: cfg.Imot.UserAgent,
		Log:       log,
	})
	if err != nil {
		st.Close()
		return nil, err
	}

	loc, _ := time.LoadLocation(cfg.Schedule.Timezone) // validated by config.Load
	enr := enricher.New(client, st, cfg.Enricher.MaxAttempts, log)
	batch := cfg.Enricher.BatchSize
	if !cfg.Enricher.Enabled {
		batch = 0
	}
	sched := scheduler.New(scheduler.Config{
		Location:    loc,
		FullAt:      cfg.Schedule.FullAt,
		QuickEvery:  cfg.Schedule.QuickEvery.Duration,
		RetryAfter:  cfg.Schedule.RetryAfter.Duration,
		EnrichBatch: batch,
	}, st, crawler.New(client, log), tracker.New(st), enr, client, log)

	return &app{cfg: cfg, store: st, client: client, units: units, scheduler: sched, enricher: enr, location: loc, log: log}, nil
}

func (a *app) run(ctx context.Context) error {
	if len(a.units) == 0 {
		return errors.New("no units in the config; add at least one [[unit]]")
	}
	if ok, err := catalog.EnsureFresh(ctx, a.client, a.store); err != nil {
		a.log.Warn("could not refresh the imot.bg catalog", "err", err)
	} else if ok {
		if err := a.checkUnits(ctx, false); err != nil {
			return err
		}
	}

	srv := &http.Server{Addr: a.cfg.Listen, Handler: handler(a.store, a.location, a.log), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		a.log.Info("web page and API listening", "addr", a.cfg.Listen)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.log.Error("API server stopped", "err", err)
		}
	}()

	a.log.Info("scheduler started", "units", len(a.units))
	err := a.scheduler.Run(ctx)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	srv.Shutdown(shutdownCtx)
	return err
}

// handler serves the web page at / and the JSON API next to it.
func handler(st *store.Store, loc *time.Location, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	web.New(st, loc, log).Register(mux)
	mux.Handle("/", api.New(st, log).Handler())
	return mux
}

// checkUnits fails if a configured unit isn't a valid imot.bg search.
func (a *app) checkUnits(ctx context.Context, reportOK bool) error {
	keys := make([]store.UnitKey, len(a.units))
	for i, u := range a.units {
		keys[i] = u.UnitKey
	}
	unknown, err := catalog.Unknown(ctx, a.store, keys)
	if err != nil {
		return err
	}
	if len(unknown) > 0 {
		return fmt.Errorf("these units don't exist on imot.bg (check the slugs): %v", unknown)
	}
	if reportOK {
		a.log.Info("all units exist on imot.bg", "units", len(keys))
	}
	return nil
}

func (a *app) sweepOnce(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sweep", flag.ExitOnError)
	unitID := fs.Int64("unit", 0, "unit ID (0 = all active units)")
	kind := fs.String("kind", "quick", "quick or full")
	fs.Parse(args)
	if *kind != string(store.Quick) && *kind != string(store.Full) {
		return fmt.Errorf("-kind must be quick or full")
	}
	ran := 0
	for _, u := range a.units {
		if *unitID != 0 && u.ID != *unitID {
			continue
		}
		if err := a.scheduler.RunSweep(ctx, u, store.SweepKind(*kind)); err != nil {
			return err
		}
		ran++
	}
	if ran == 0 {
		return fmt.Errorf("no active unit with ID %d", *unitID)
	}
	return nil
}
