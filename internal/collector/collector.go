// Package collector is the laptop side of the daily intake: it asks the server which scenarios to
// collect (with their thresholds and query versions), runs each scenario's steps and the seller
// contacts query through the local DK data connector, saves a private snapshot file and sends it
// to the server's intake API. It needs no app database and holds no database credentials.
package collector

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// Outcome statuses of one scenario.
const (
	StatusSent       = "sent"        // collected and accepted by the server
	StatusNotSent    = "not_sent"    // a database could not be reached; no query outcome is unknown, safe to retry
	StatusFailed     = "failed"      // a query failed or the server refused the snapshot; do not retry automatically
	StatusPushFailed = "push_failed" // collected, but the server could not be reached; the file is kept for a re-push
)

// Config of one collector run.
type Config struct {
	ServerURL  string            // e.g. https://seller-care.example.internal
	Token      string            // intake API key (from the macOS Keychain, never from the repo)
	Roles      map[string]string // scenario source role -> connector alias
	OutDir     string            // private folder for snapshot files
	Only       string            // optional scenario code
	Force      bool              // ignore today's state file (collect again even if sent or failed)
	MaxRows    int               // per query; more rows aborts the scenario (nothing partial is sent)
	TimeoutSec int               // per query
	KeepDays   int               // day folders (snapshots hold seller names and numbers) older than this are deleted; 0 keeps all
	TZ         *time.Location
	Log        *slog.Logger
	HTTP       *http.Client
}

// Outcome of one scenario.
type Outcome struct {
	Code    string
	Name    string
	Status  string
	File    string
	Sellers int
	Err     error
}

// ParseRoles reads "role=alias,role=alias".
func ParseRoles(s string) (map[string]string, error) {
	out := map[string]string{}
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, ok := strings.Cut(part, "=")
		if !ok || strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" {
			return nil, fmt.Errorf("نقش منبع %q باید به شکل role=alias باشد", part)
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil, errors.New("هیچ نقش منبعی تعریف نشده است (HT_CONNECTOR_ROLES)")
	}
	return out, nil
}

func (c *Config) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

func (c *Config) url(path string) string { return strings.TrimRight(c.ServerURL, "/") + path }

// FetchConfig asks the server what to collect today.
func FetchConfig(ctx context.Context, c *Config) (*engine.IntakeConfig, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/api/intake/config"), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: سرور در دسترس نیست: %v", errUnreachable, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("سرور تنظیمات را نداد (%d): %s", resp.StatusCode, apiError(body))
	}
	var cfg engine.IntakeConfig
	if err := json.Unmarshal(body, &cfg); err != nil {
		return nil, fmt.Errorf("پاسخ تنظیمات سرور خوانا نبود: %w", err)
	}
	return &cfg, nil
}

var errUnreachable = errors.New("server unreachable")

// IsUnreachable reports whether err means the server could not be reached at all.
func IsUnreachable(err error) bool { return errors.Is(err, errUnreachable) }

// Run collects and sends every scenario the server asks for. Scenarios are independent: one
// failing does not stop the others.
func Run(ctx context.Context, c *Config) ([]Outcome, error) {
	rc, err := FetchConfig(ctx, c)
	if err != nil {
		return nil, err
	}
	eng := &engine.Engine{Ex: sources.New(nil), TZ: c.TZ, Log: c.Log, Defs: scenarios.Default(false)}
	if c.KeepDays > 0 {
		PruneOld(c.OutDir, rc.Day, c.KeepDays, c.Log)
	}
	state := loadState(c.OutDir, rc.Day)
	var out []Outcome
	for _, is := range rc.Scenarios {
		if c.Only != "" && !strings.EqualFold(c.Only, is.Code) {
			continue
		}
		prev := state[is.Code]
		var o Outcome
		switch {
		case !c.Force && (prev.Status == StatusSent || prev.Status == StatusFailed):
			// Final for today: sent, or a failure whose outcome must not be retried automatically.
			o = Outcome{Code: is.Code, Status: prev.Status, File: prev.File, Sellers: prev.Sellers}
			if prev.Error != "" {
				o.Err = errors.New(prev.Error)
			}
			o.Name = is.Name
			logOutcome(c.Log, o, "already final today")
			out = append(out, o)
			continue
		case !c.Force && prev.Status == StatusPushFailed && prev.File != "":
			o = push(ctx, c, Outcome{Code: is.Code, File: prev.File, Sellers: prev.Sellers})
		default:
			o = collectOne(ctx, c, eng, rc, is)
			if o.Status == "" {
				o = push(ctx, c, o)
			}
		}
		state[is.Code] = stateEntry{Status: o.Status, File: o.File, Sellers: o.Sellers, Error: errText(o.Err), At: time.Now().Format(time.RFC3339)}
		if err := saveState(c.OutDir, rc.Day, state); err != nil {
			return out, err
		}
		o.Name = is.Name
		logOutcome(c.Log, o, "")
		out = append(out, o)
	}
	return out, nil
}

// logOutcome writes one line per scenario. The daily runner reads "code=... status=failed name=..."
// from these lines to name the failed scenarios and the retry command in its notification.
func logOutcome(log *slog.Logger, o Outcome, note string) {
	args := []any{"code", o.Code, "status", o.Status, "name", o.Name, "sellers", o.Sellers}
	if note != "" {
		args = append(args, "note", note)
	}
	if o.Err == nil {
		log.Info("scenario", append(args, "file", o.File)...)
		return
	}
	log.Warn("scenario", append(args, "err", o.Err)...)
	if o.Status == StatusFailed {
		log.Warn("retry", "code", o.Code, "how", "after checking the error above: run-daily.sh --retry "+o.Code)
	}
}

func (c *Config) source(role string) (*store.DataSource, error) {
	alias, ok := c.Roles[role]
	if !ok {
		return nil, fmt.Errorf("برای نقش %s منبع کانکتور تعریف نشده است", role)
	}
	return &store.DataSource{Name: alias, Kind: sources.KindConnector, DSNEnv: alias, Active: true,
		MaxRows: c.MaxRows, TimeoutSec: c.TimeoutSec}, nil
}

func collectOne(ctx context.Context, c *Config, eng *engine.Engine, rc *engine.IntakeConfig, is engine.IntakeScenario) Outcome {
	o := Outcome{Code: is.Code}
	fail := func(err error) Outcome {
		o.Err = err
		o.Status = StatusFailed
		if errors.Is(err, sources.ErrNotSent) {
			o.Status = StatusNotSent
		}
		return o
	}
	def := eng.Defs.Get(is.Code)
	if def == nil {
		return fail(fmt.Errorf("سناریوی %s روی لپ‌تاپ تعریف نشده است؛ کد لپ‌تاپ را به‌روز کنید", is.Code))
	}
	if !equal(engine.StepHashes(def), is.StepSHA) {
		return fail(errors.New("نسخهٔ کوئری‌های لپ‌تاپ و سرور یکی نیست؛ هر دو باید از یک commit ساخته شوند"))
	}
	if engine.SHA256Hex(rc.Contacts.SQL) != rc.Contacts.SHA {
		return fail(errors.New("کوئری اطلاعات تماس سرور با hash خودش نمی‌خواند"))
	}
	srcs := make([]*store.DataSource, len(def.Steps))
	for i, st := range def.Steps {
		s, err := c.source(st.Role)
		if err != nil {
			return fail(err)
		}
		srcs[i] = s
	}
	params := normalize(is.Params)
	asOf := time.Now()
	res, steps, err := eng.CollectWith(ctx, def, srcs, params, sources.PurposeRun)
	if err != nil {
		return fail(err)
	}
	profiles, err := contacts(ctx, c, eng, rc.Contacts, res, params)
	if err != nil {
		return fail(err)
	}
	snap := engine.ScenarioSnapshot{Code: is.Code, AsOf: asOf, Receipt: newUUID(), Complete: true,
		Result: *res, Steps: steps, StepSHA: is.StepSHA, Profiles: profiles}
	o.Sellers = len(res.Rows)
	path, err := save(c.OutDir, rc.Day, is.Code, snap)
	if err != nil {
		return fail(err)
	}
	o.File = path
	return o
}

// contacts runs the seller contacts query for the snapshot's sellers, 200 at a time.
func contacts(ctx context.Context, c *Config, eng *engine.Engine, ic engine.IntakeContacts, res *sources.Result, params map[string]any) (*sources.Result, error) {
	out := &sources.Result{}
	sid := -1
	for i, col := range res.Columns {
		if strings.EqualFold(col, "seller_id") {
			sid = i
		}
	}
	var ids []int64
	seen := map[int64]bool{}
	for _, row := range res.Rows {
		if sid < 0 {
			break
		}
		id, err := strconv.ParseInt(strings.TrimSpace(row[sid]), 10, 64)
		if err == nil && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	src, err := c.source(ic.Role)
	if err != nil {
		return nil, err
	}
	for start := 0; start < len(ids); start += engine.ContactBatch {
		p := make(map[string]any, len(params)+1)
		for k, v := range params {
			p[k] = v
		}
		p["seller_ids"] = ids[start:min(start+engine.ContactBatch, len(ids))]
		r, err := eng.Ex.Query(ctx, src, ic.SQL, p, sources.PurposeContacts)
		if err != nil {
			return nil, fmt.Errorf("کوئری اطلاعات تماس سلرها: %w", err)
		}
		if r.Truncated {
			return nil, errors.New("خروجی کوئری اطلاعات تماس بیش از سقف بود؛ هیچ داده‌ای فرستاده نشد")
		}
		if out.Columns == nil {
			out.Columns = r.Columns
		} else if !equal(out.Columns, r.Columns) {
			return nil, errors.New("ستون‌های کوئری اطلاعات تماس بین دسته‌ها فرق کرد")
		}
		out.Rows = append(out.Rows, r.Rows...)
	}
	return out, nil
}

// normalize turns integral JSON numbers into int64, as the server's Params does.
func normalize(p map[string]any) map[string]any {
	out := make(map[string]any, len(p))
	for k, v := range p {
		if f, ok := v.(float64); ok && f == float64(int64(f)) {
			v = int64(f)
		}
		out[k] = v
	}
	return out
}

func save(dir, day, code string, snap engine.ScenarioSnapshot) (string, error) {
	d := filepath.Join(dir, day)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return "", err
	}
	b, err := json.Marshal(snap)
	if err != nil {
		return "", err
	}
	path := filepath.Join(d, code+".json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return "", err
	}
	return path, os.Rename(tmp, path)
}

func push(ctx context.Context, c *Config, o Outcome) Outcome {
	err := PushFile(ctx, c, o.Code, o.File)
	switch {
	case err == nil:
		o.Status = StatusSent
	case IsUnreachable(err):
		o.Status, o.Err = StatusPushFailed, err
	default:
		o.Status, o.Err = StatusFailed, err
	}
	return o
}

// PushFile sends a saved snapshot file to the server.
func PushFile(ctx context.Context, c *Config, code, path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url("/api/intake/"+code), bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", errUnreachable, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout {
		return fmt.Errorf("%w: سرور پاسخ %d داد", errUnreachable, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("سرور ورودی %s را نپذیرفت (%d): %s", code, resp.StatusCode, apiError(body))
	}
	return nil
}

func apiError(body []byte) string {
	var v struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(body, &v) == nil && v.Error != "" {
		return v.Error
	}
	s := strings.TrimSpace(string(body))
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// stateEntry is one scenario's result for the day, kept in <out>/<day>/state.json.
type stateEntry struct {
	Status  string `json:"status"`
	File    string `json:"file,omitempty"`
	Sellers int    `json:"sellers"`
	Error   string `json:"error,omitempty"`
	At      string `json:"at"`
}

func loadState(dir, day string) map[string]stateEntry {
	st := map[string]stateEntry{}
	b, err := os.ReadFile(filepath.Join(dir, day, "state.json"))
	if err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st
}

// CheckDir makes sure the snapshot folder exists, is private, and can be listed and written.
func CheckDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if _, err := os.ReadDir(dir); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".preflight-*")
	if err != nil {
		return err
	}
	name := f.Name()
	f.Close()
	return os.Remove(name)
}

var dayDir = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// PruneOld deletes day folders (YYYY-MM-DD) more than keep days before day. Only folders that hold
// nothing but this collector's own files (*.json, state.json.tmp) are touched, so a wrong output
// folder setting cannot delete anything else.
func PruneOld(dir, day string, keep int, log *slog.Logger) {
	today, err := time.Parse("2006-01-02", day)
	if err != nil || keep <= 0 {
		return
	}
	cutoff := today.AddDate(0, 0, -keep)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !dayDir.MatchString(e.Name()) {
			continue
		}
		d, err := time.Parse("2006-01-02", e.Name())
		if err != nil || !d.Before(cutoff) {
			continue
		}
		path := filepath.Join(dir, e.Name())
		files, err := os.ReadDir(path)
		if err != nil {
			continue
		}
		ours := true
		for _, f := range files {
			if !f.Type().IsRegular() || !(strings.HasSuffix(f.Name(), ".json") || f.Name() == "state.json.tmp") {
				ours = false
				break
			}
		}
		if !ours {
			log.Warn("old day folder kept: it holds files that are not the collector's", "folder", e.Name())
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			log.Warn("old day folder not deleted", "folder", e.Name(), "err", err)
			continue
		}
		log.Info("old day folder deleted", "folder", e.Name(), "keep_days", keep)
	}
}

func saveState(dir, day string, st map[string]stateEntry) error {
	d := filepath.Join(dir, day)
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(st, "", "  ")
	tmp := filepath.Join(d, "state.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(d, "state.json"))
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Retryable reports whether any outcome may be retried automatically later today.
func Retryable(out []Outcome) bool {
	for _, o := range out {
		if o.Status == StatusNotSent || o.Status == StatusPushFailed {
			return true
		}
	}
	return false
}
