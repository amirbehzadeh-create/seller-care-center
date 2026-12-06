// Command htcrm is Seller Care Center, the Human Touch call-planning CRM.
//
//	htcrm serve                    run the web app + scheduler (applies migrations first)
//	htcrm migrate                  apply database migrations
//	htcrm user create -u NAME -r admin|supervisor|agent [-n "Display Name"]   (password read from HT_NEW_PASSWORD or prompt)
//	htcrm run -scenario CODE       run one scenario now (manual trigger)
//	htcrm replan                   roll over missed calls and re-plan
//	htcrm demo-setup               register the demo data source and three sample scenarios (local testing only)
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-sql-driver/mysql"

	"htcrm/internal/auth"
	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/scheduler"
	"htcrm/internal/sources"
	"htcrm/internal/store"
	"htcrm/internal/web"

	_ "time/tzdata" // embed time zone data so Asia/Tehran works on minimal servers/images
)

// readSnapshot gates local imports before opening the protected file.
func readSnapshot(dsn, path string) (engine.ScenarioSnapshot, error) {
	var snapshot engine.ScenarioSnapshot
	db, err := mysql.ParseDSN(dsn)
	if err != nil || db.Net != "tcp" {
		return snapshot, errors.New("snapshot import requires a loopback app database")
	}
	host, _, err := net.SplitHostPort(db.Addr)
	if err != nil || (host != "localhost" && !net.ParseIP(host).IsLoopback()) {
		return snapshot, errors.New("snapshot import requires a loopback app database")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 2<<20 {
		return snapshot, errors.New("snapshot file must be private and at most 2 MB")
	}
	file, err := os.Open(path)
	if err != nil {
		return snapshot, err
	}
	defer file.Close()
	d := json.NewDecoder(io.LimitReader(file, 2<<20))
	d.DisallowUnknownFields()
	if err := d.Decode(&snapshot); err != nil {
		return snapshot, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return snapshot, errors.New("snapshot file must contain one complete result")
	}
	return snapshot, nil
}

type config struct {
	DBDSN        string
	Addr         string
	TZ           string
	CookieSecure bool
	Scheduler    bool
	LogLevel     string
}

func loadConfig() config {
	c := config{
		DBDSN:        os.Getenv("HT_DB_DSN"),
		Addr:         envOr("HT_HTTP_ADDR", ":8080"),
		TZ:           envOr("HT_TZ", "Asia/Tehran"),
		CookieSecure: os.Getenv("HT_COOKIE_SECURE") == "true",
		Scheduler:    envOr("HT_SCHEDULER", "true") == "true",
		LogLevel:     envOr("HT_LOG_LEVEL", "info"),
	}
	return c
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	cfg := loadConfig()
	level := slog.LevelInfo
	if cfg.LogLevel == "debug" {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	switch os.Args[1] {
	case "collect":
		os.Exit(collectCmd(cfg, log, os.Args[2:]))
	case "connector-manifest":
		if err := connectorManifestCmd(os.Args[2:]); err != nil {
			log.Error("fatal", "err", err)
			os.Exit(1)
		}
		return
	}
	if err := run(cfg, log, os.Args[1], os.Args[2:]); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: htcrm <serve|migrate|user|run|replan|demo-setup|collect|connector-manifest> [flags]`)
}

func run(cfg config, log *slog.Logger, cmd string, args []string) error {
	if cfg.DBDSN == "" {
		return errors.New("HT_DB_DSN is not set")
	}
	tz, err := time.LoadLocation(cfg.TZ)
	if err != nil {
		return fmt.Errorf("time zone %s: %w (on minimal images install tzdata)", cfg.TZ, err)
	}
	st, err := store.Open(cfg.DBDSN)
	if err != nil {
		return err
	}
	defer st.DB.Close()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ex := sources.New(st)
	defer ex.Close()
	eng := engine.New(st, ex, tz, log)
	// Demo scenarios (local fake data) only when HT_DEMO=true, or for demo-setup itself.
	demo := os.Getenv("HT_DEMO") == "true" || cmd == "demo-setup"
	eng.Defs = scenarios.Default(demo)
	// migrate applies the schema and makes the scenarios table follow the scenarios defined in code.
	migrate := func() error {
		applied, err := st.Migrate(ctx)
		for _, a := range applied {
			log.Info("migration applied", "file", a)
		}
		if err != nil {
			return err
		}
		return eng.SyncDefinitions(ctx)
	}

	switch cmd {
	case "migrate":
		return migrate()

	case "serve":
		if err := migrate(); err != nil {
			return err
		}
		if err := st.FailStaleRuns(ctx, 0); err != nil {
			return err
		}
		srv, err := web.New(eng, log, cfg.CookieSecure)
		if err != nil {
			return err
		}
		httpSrv := &http.Server{Addr: cfg.Addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout: 30 * time.Second, WriteTimeout: 15 * time.Minute, IdleTimeout: 2 * time.Minute}
		if cfg.Scheduler {
			go (&scheduler.Scheduler{E: eng}).Start(ctx)
			log.Info("scheduler started")
		}
		go func() {
			<-ctx.Done()
			sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			_ = httpSrv.Shutdown(sctx)
		}()
		log.Info("listening", "addr", cfg.Addr, "tz", cfg.TZ)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil

	case "user":
		if len(args) == 0 || args[0] != "create" {
			return errors.New("usage: htcrm user create -u NAME -r ROLE [-n DISPLAY]")
		}
		fs := flag.NewFlagSet("user create", flag.ContinueOnError)
		u := fs.String("u", "", "username")
		r := fs.String("r", store.RoleAgent, "role: admin|supervisor|agent")
		n := fs.String("n", "", "display name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *u == "" {
			return errors.New("-u is required")
		}
		if err := migrate(); err != nil {
			return err
		}
		pw := os.Getenv("HT_NEW_PASSWORD")
		if pw == "" {
			fmt.Fprint(os.Stderr, "password (min 8 chars): ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			pw = strings.TrimRight(line, "\r\n")
		}
		h, err := auth.HashPassword(pw)
		if err != nil {
			return err
		}
		name := *n
		if name == "" {
			name = *u
		}
		id, err := st.CreateUser(ctx, store.User{Username: strings.ToLower(*u), DisplayName: name, Role: *r, PasswordHash: h})
		if err != nil {
			return err
		}
		log.Info("user created", "id", id, "username", *u, "role", *r)
		return nil

	case "run":
		fs := flag.NewFlagSet("run", flag.ContinueOnError)
		code := fs.String("scenario", "", "scenario code")
		snapshotPath := fs.String("snapshot", "", "complete private snapshot file for a loopback app database")
		if err := fs.Parse(args); err != nil {
			return err
		}
		scs, err := st.Scenarios(ctx)
		if err != nil {
			return err
		}
		for _, sc := range scs {
			if strings.EqualFold(sc.Code, *code) {
				var r *store.Run
				var err error
				if *snapshotPath == "" {
					r, err = eng.RunScenario(ctx, sc.ID, "manual", 0)
				} else {
					snapshot, readErr := readSnapshot(cfg.DBDSN, *snapshotPath)
					if readErr != nil {
						return readErr
					}
					r, err = eng.RunSnapshot(ctx, sc.ID, snapshot)
				}
				if r != nil {
					log.Info("run finished", "status", r.Status, "rows", r.RowsReturned, "sellers", r.SellersCount, "new_cases", r.CasesNew,
						"suppressed", r.SignalsSuppressed, "resolved", r.SignalsResolved)
				}
				return err
			}
		}
		return fmt.Errorf("scenario %q not found", *code)

	case "replan":
		sum, err := eng.Replan(ctx)
		log.Info("replan", "planned", sum.Planned, "backlog", sum.Backlog, "rolled_over", sum.RolledOver, "unpinned", sum.Unpinned)
		return err

	case "demo-setup":
		if err := migrate(); err != nil {
			return err
		}
		return demoSetup(ctx, eng, log)
	}
	usage()
	return fmt.Errorf("unknown command %q", cmd)
}
