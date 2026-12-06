package collector

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestPruneOld(t *testing.T) {
	dir := t.TempDir()
	mk := func(day string, files ...string) {
		t.Helper()
		os.MkdirAll(filepath.Join(dir, day), 0o700)
		for _, f := range files {
			os.WriteFile(filepath.Join(dir, day, f), []byte("{}"), 0o600)
		}
	}
	mk("2026-11-01", "CALL-03.json", "state.json") // older than 14 days: deleted
	mk("2026-11-22", "CALL-03.json", "state.json") // exactly 14 days: kept
	mk("2026-12-06", "CALL-03.json", "state.json") // today: kept
	mk("2026-10-01", "CALL-03.json", "notes.txt")  // old, but holds a foreign file: kept
	mk("old-stuff", "a.json")                      // not a day folder: kept
	PruneOld(dir, "2026-12-06", 14, slog.New(slog.NewTextHandler(io.Discard, nil)))
	for name, want := range map[string]bool{"2026-11-01": false, "2026-11-22": true, "2026-12-06": true, "2026-10-01": true, "old-stuff": true} {
		_, err := os.Stat(filepath.Join(dir, name))
		if got := err == nil; got != want {
			t.Errorf("%s: exists=%v, want %v", name, got, want)
		}
	}
}
