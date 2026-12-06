package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"htcrm/internal/collector"
	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/sqlguard"
)

// Exit codes of "htcrm collect", read by the laptop runner script.
const (
	exitOK        = 0 // every scenario sent (or final for today)
	exitFailed    = 1 // at least one scenario failed in a way that must not be retried automatically
	exitRetryable = 3 // something may be retried later today (database or server not reachable)
)

// collectCmd runs on the analyst's laptop: no app database, no credentials (the connector has them).
func collectCmd(cfg config, log *slog.Logger, args []string) int {
	fs := flag.NewFlagSet("collect", flag.ContinueOnError)
	only := fs.String("scenario", "", "collect only this scenario code")
	out := fs.String("out", envOr("HT_COLLECT_DIR", ""), "private folder for snapshot files")
	force := fs.Bool("force", false, "collect again even if today's state says sent or failed")
	preflight := fs.Bool("preflight", false, "only check that the snapshot folder can be read and written (no server, no query)")
	if err := fs.Parse(args); err != nil {
		return exitFailed
	}
	if *preflight {
		// macOS asks once per binary for access to Desktop/Documents; the daily runner calls this first,
		// with a time limit, so a waiting permission prompt is reported instead of hanging the job.
		if *out == "" {
			log.Error("HT_COLLECT_DIR (or -out) is required")
			return exitFailed
		}
		if err := collector.CheckDir(*out); err != nil {
			log.Error("preflight", "err", err)
			return exitFailed
		}
		log.Info("preflight ok")
		return exitOK
	}
	tz, err := time.LoadLocation(cfg.TZ)
	if err != nil {
		log.Error("time zone", "err", err)
		return exitFailed
	}
	roles, err := collector.ParseRoles(os.Getenv("HT_CONNECTOR_ROLES"))
	if err != nil {
		log.Error("roles", "err", err)
		return exitFailed
	}
	c := &collector.Config{
		ServerURL: os.Getenv("HT_INTAKE_URL"), Token: os.Getenv("HT_INTAKE_TOKEN"), Roles: roles,
		OutDir: *out, Only: *only, Force: *force, MaxRows: 20000, TimeoutSec: 300, KeepDays: keepDays(), TZ: tz, Log: log,
	}
	if c.ServerURL == "" || c.Token == "" || c.OutDir == "" {
		log.Error("HT_INTAKE_URL, HT_INTAKE_TOKEN and HT_COLLECT_DIR (or -out) are required")
		return exitFailed
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	outcomes, err := collector.Run(ctx, c)
	if err != nil {
		log.Error("collect", "err", err)
		if collector.IsUnreachable(err) {
			return exitRetryable
		}
		return exitFailed
	}
	if collector.Retryable(outcomes) {
		return exitRetryable
	}
	for _, o := range outcomes {
		if o.Status == collector.StatusFailed {
			return exitFailed
		}
	}
	return exitOK
}

// manifestEntry is one query text the connector may run for Seller Care Center.
type manifestEntry struct {
	Name   string   `json:"name"`
	Alias  string   `json:"alias"`
	SHA256 string   `json:"sha256"`
	Params []string `json:"params"`
	SQL    string   `json:"sql"`
}

// connectorManifestCmd prints every query text the daily collector will hand to the connector, with
// the connector alias of its role, so the connector's pinned list can be built and reviewed.
func connectorManifestCmd(args []string) error {
	fs := flag.NewFlagSet("connector-manifest", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	roles, err := collector.ParseRoles(os.Getenv("HT_CONNECTOR_ROLES"))
	if err != nil {
		return err
	}
	var out []manifestEntry
	add := func(name, role, q string) error {
		alias, ok := roles[role]
		if !ok {
			return fmt.Errorf("no connector alias for role %s", role)
		}
		out = append(out, manifestEntry{Name: name, Alias: alias, SHA256: engine.SHA256Hex(q), Params: sqlguard.Names(q), SQL: q})
		return nil
	}
	for _, d := range scenarios.Default(false).All() {
		for i, st := range d.Steps {
			if err := add(fmt.Sprintf("%s step %d: %s", d.Code, i+1, st.Name), st.Role, st.SQL()); err != nil {
				return err
			}
		}
	}
	if err := add("contacts", engine.ContactsRole, engine.DefaultContactSQL); err != nil {
		return err
	}
	if len(out) == 0 {
		return errors.New("no queries")
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(out)
}

// keepDays reads HT_COLLECT_KEEP_DAYS (default 14; 0 keeps every day folder).
func keepDays() int {
	v := strings.TrimSpace(os.Getenv("HT_COLLECT_KEEP_DAYS"))
	if v == "" {
		return 14
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 14
	}
	return n
}
