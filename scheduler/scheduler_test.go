package scheduler

import (
	"testing"
	"time"

	"github.com/c0re-dump/property-crawler/store"
)

func TestDue(t *testing.T) {
	sofia, _ := time.LoadLocation("Europe/Sofia")
	cfg := Config{Location: sofia, FullAt: []string{"06:00", "18:00"}, QuickEvery: 45 * time.Minute, RetryAfter: 30 * time.Minute}
	at := func(s string) *time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, sofia)
		if err != nil {
			t.Fatal(err)
		}
		return &v
	}
	now := *at("2026-12-08 10:00")

	cases := []struct {
		name string
		t    store.SweepTimes
		want store.SweepKind
	}{
		{"brand new unit", store.SweepTimes{}, store.Full},
		{"full done after 06:00, quick recent",
			store.SweepTimes{LastFullComplete: at("2026-12-08 06:01"), LastFullAttempt: at("2026-12-08 06:01"), LastAny: at("2026-12-08 09:30")}, ""},
		{"full done after 06:00, quick stale",
			store.SweepTimes{LastFullComplete: at("2026-12-08 06:01"), LastFullAttempt: at("2026-12-08 06:01"), LastAny: at("2026-12-08 09:00")}, store.Quick},
		{"last full was yesterday evening",
			store.SweepTimes{LastFullComplete: at("2026-12-07 18:05"), LastFullAttempt: at("2026-12-07 18:05"), LastAny: at("2026-12-08 09:50")}, store.Full},
		{"full failed 10 minutes ago: wait before retrying",
			store.SweepTimes{LastFullComplete: at("2026-12-07 18:05"), LastFullAttempt: at("2026-12-08 09:50"), LastAny: at("2026-12-08 09:50")}, ""},
		{"full failed 40 minutes ago: retry",
			store.SweepTimes{LastFullComplete: at("2026-12-07 18:05"), LastFullAttempt: at("2026-12-08 09:20"), LastAny: at("2026-12-08 09:20")}, store.Full},
		{"never completed a full sweep, last attempt failed just now",
			store.SweepTimes{LastFullAttempt: at("2026-12-08 09:55"), LastAny: at("2026-12-08 09:55")}, ""},
	}
	for _, c := range cases {
		got, _ := Due(now, c.t, cfg)
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}

	// just after midnight, the latest slot is yesterday's 18:00
	early := *at("2026-12-08 00:30")
	got, _ := Due(early, store.SweepTimes{LastFullComplete: at("2026-12-07 18:10"), LastAny: at("2026-12-08 00:10")}, cfg)
	if got != "" {
		t.Errorf("after midnight: got %q, want nothing due", got)
	}
}
