package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"htcrm/internal/jalali"
	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// ---------- scenarios defined in code ----------
//
// A scenario's queries live in internal/scenarios (code, reviewed and tested), not in the panel.
// The scenarios table keeps only what the admin may change (active, priority, schedule, thresholds,
// call script, deadline) plus a snapshot of the queries of each version. Each step names a source
// role; settings "scenario_source.<role>" say which data source plays that role.

// SettingRolePrefix + role = data source id for that role.
const SettingRolePrefix = "scenario_source."

// StepBatch is how many sellers go into one :seller_ids filter query.
const StepBatch = 200

// ErrTruncated means a step returned more rows than its source allows; nothing may be imported.
var ErrTruncated = errors.New("truncated")

// Def returns the code definition of a scenario row.
func (e *Engine) Def(sc *store.Scenario) (*scenarios.Definition, error) {
	d := e.Defs.Get(sc.Code)
	if d == nil {
		return nil, fmt.Errorf("سناریوی %s در کد تعریف نشده است؛ فقط سناریوهای تعریف‌شده در کد اجرا می‌شوند", sc.Code)
	}
	return d, nil
}

// RoleSources returns the configured source id per role.
func (e *Engine) RoleSources(ctx context.Context) (map[string]int64, error) {
	set, err := e.St.Settings(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]int64{}
	for k, v := range set {
		if role, ok := strings.CutPrefix(k, SettingRolePrefix); ok {
			if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && id > 0 {
				out[role] = id
			}
		}
	}
	return out, nil
}

// SetRoleSource maps a role to a data source (0 removes the mapping).
func (e *Engine) SetRoleSource(ctx context.Context, role string, sourceID int64) error {
	v := ""
	if sourceID > 0 {
		v = strconv.FormatInt(sourceID, 10)
	}
	return e.St.SetSetting(ctx, SettingRolePrefix+role, v)
}

// RoleSource returns the data source mapped to a role.
func (e *Engine) RoleSource(ctx context.Context, role string) (*store.DataSource, error) {
	m, err := e.RoleSources(ctx)
	if err != nil {
		return nil, err
	}
	id := m[role]
	if id == 0 {
		return nil, fmt.Errorf("برای «%s» منبع داده‌ای انتخاب نشده است (ادمین ← منابع داده ← منبع هر نقش)", scenarios.RoleLabel(role))
	}
	src, err := e.St.Source(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, fmt.Errorf("منبع دادهٔ «%s» پیدا نشد؛ دوباره انتخابش کنید", scenarios.RoleLabel(role))
	}
	return src, err
}

// PrimarySource is the source of a scenario's first step (the one the schedule and its limits follow).
func (e *Engine) PrimarySource(ctx context.Context, sc *store.Scenario) (*store.DataSource, error) {
	d, err := e.Def(sc)
	if err != nil {
		return nil, err
	}
	return e.RoleSource(ctx, d.Steps[0].Role)
}

// StepSources returns the data source of every step, in step order. It fails when a role has no
// source or its source is inactive, so a run can stop before querying anything (a missing source
// for step 2 must not cost a heavy step-1 query first).
func (e *Engine) StepSources(ctx context.Context, d *scenarios.Definition) ([]*store.DataSource, error) {
	out := make([]*store.DataSource, len(d.Steps))
	for i, step := range d.Steps {
		src, err := e.RoleSource(ctx, step.Role)
		if err != nil {
			return nil, fmt.Errorf("مرحلهٔ %d (%s): %w", i+1, step.Name, err)
		}
		if !src.Active {
			return nil, fmt.Errorf("مرحلهٔ %d (%s): منبع داده %s غیرفعال است", i+1, step.Name, src.Name)
		}
		out[i] = src
	}
	return out, nil
}

// StepStat is what one step did.
type StepStat struct {
	Name     string
	Source   string
	In, Kept int // sellers before and after the step (first step: In = rows)
}

// Collect runs every step of a definition and returns one result: the first step's rows (candidates)
// with the columns of every later step appended. A later step runs on the sellers still left, in
// batches with :seller_ids; a seller it does not return is dropped (or kept with empty values when
// the step says MissingKeep), and the step's Keep rule can drop it on its values.
// Any error or truncated step fails the whole collection: a partial list must never look complete.
func (e *Engine) Collect(ctx context.Context, d *scenarios.Definition, params map[string]any, firstPurpose string) (*sources.Result, []StepStat, error) {
	srcs, err := e.StepSources(ctx, d)
	if err != nil {
		return nil, nil, err
	}
	return e.CollectWith(ctx, d, srcs, params, firstPurpose)
}

// CollectWith runs the steps on the given sources (one per step, in order). It needs no app database,
// so the laptop collector uses it with connector sources.
func (e *Engine) CollectWith(ctx context.Context, d *scenarios.Definition, srcs []*store.DataSource, params map[string]any, firstPurpose string) (*sources.Result, []StepStat, error) {
	var stats []StepStat
	if len(srcs) != len(d.Steps) {
		return nil, nil, fmt.Errorf("تعداد منبع‌ها با تعداد مرحله‌ها یکی نیست")
	}
	first, src := d.Steps[0], srcs[0]
	res, err := e.Ex.Query(ctx, src, first.SQL(), params, firstPurpose)
	if err != nil {
		return nil, nil, fmt.Errorf("مرحلهٔ ۱ (%s): %w", first.Name, err)
	}
	if res.Truncated {
		return res, nil, fmt.Errorf("%w: خروجی مرحلهٔ ۱ بیش از سقف %d ردیف منبع %s بود؛ برای جلوگیری از لیست ناقص، هیچ داده‌ای وارد نشد", ErrTruncated, src.MaxRows, src.Name)
	}
	sid := findCol(res.Columns, colSeller)
	if sid < 0 {
		return res, nil, errors.New("خروجی مرحلهٔ ۱ ستون seller_id ندارد")
	}
	stats = append(stats, StepStat{Name: first.Name, Source: src.Name, In: len(res.Rows), Kept: countSellers(res.Rows, sid)})

	for i, step := range d.Steps[1:] {
		n := i + 2
		ids := distinctSellers(res.Rows, sid)
		st := StepStat{Name: step.Name, In: len(ids)}
		if len(ids) == 0 {
			stats = append(stats, st)
			continue
		}
		ssrc := srcs[n-1]
		st.Source = ssrc.Name
		var cols []string
		got := map[int64][]string{}
		for start := 0; start < len(ids); start += StepBatch {
			p := make(map[string]any, len(params)+1)
			for k, v := range params {
				p[k] = v
			}
			p["seller_ids"] = ids[start:min(start+StepBatch, len(ids))]
			r, err := e.Ex.Query(ctx, ssrc, step.SQL(), p, sources.PurposeStep)
			if err != nil {
				return nil, nil, fmt.Errorf("مرحلهٔ %d (%s): %w", n, step.Name, err)
			}
			if r.Truncated {
				return nil, nil, fmt.Errorf("%w: خروجی مرحلهٔ %d بیش از سقف %d ردیف منبع %s بود؛ هیچ داده‌ای وارد نشد", ErrTruncated, n, ssrc.MaxRows, ssrc.Name)
			}
			cols = r.Columns
			k := findCol(cols, colSeller)
			if k < 0 {
				return nil, nil, fmt.Errorf("خروجی مرحلهٔ %d ستون seller_id ندارد", n)
			}
			for _, row := range r.Rows {
				id, err := strconv.ParseInt(strings.TrimSpace(row[k]), 10, 64)
				if err != nil {
					continue
				}
				if _, seen := got[id]; !seen {
					got[id] = row
				}
			}
		}
		// Columns this step adds (seller_id is already there; a clashing name gets the step number).
		var add []int
		existing := map[string]bool{}
		for _, c := range res.Columns {
			existing[strings.ToLower(c)] = true
		}
		for j, c := range cols {
			if strings.EqualFold(c, "seller_id") {
				continue
			}
			add = append(add, j)
			name := c
			if existing[strings.ToLower(name)] {
				name = fmt.Sprintf("s%d_%s", n, c)
			}
			existing[strings.ToLower(name)] = true
			res.Columns = append(res.Columns, name)
		}
		keepMissing := step.Missing == scenarios.MissingKeep
		var rows [][]string
		for _, row := range res.Rows {
			id, err := strconv.ParseInt(strings.TrimSpace(row[sid]), 10, 64)
			if err != nil {
				continue
			}
			vals, ok := got[id]
			ext := make([]string, len(add))
			if ok {
				v := scenarios.Values{}
				for x, j := range add {
					ext[x] = vals[j]
					v[cols[j]] = vals[j]
				}
				if step.Keep != nil && !step.Keep(v) {
					continue
				}
			} else if !keepMissing {
				continue
			}
			nr := make([]string, 0, len(row)+len(ext))
			rows = append(rows, append(append(nr, row...), ext...))
		}
		res.Rows = rows
		st.Kept = countSellers(rows, sid)
		stats = append(stats, st)
	}
	return res, stats, nil
}

func distinctSellers(rows [][]string, col int) []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, r := range rows {
		id, err := strconv.ParseInt(strings.TrimSpace(r[col]), 10, 64)
		if err != nil || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func countSellers(rows [][]string, col int) int { return len(distinctSellers(rows, col)) }

// StepNotes renders the per-step counts of a multi-step run ("" for a single step).
func StepNotes(stats []StepStat) string {
	if len(stats) < 2 {
		return ""
	}
	parts := make([]string, 0, len(stats))
	for i, s := range stats {
		if i == 0 {
			parts = append(parts, fmt.Sprintf("مرحلهٔ ۱: %d سلر", s.Kept))
			continue
		}
		parts = append(parts, fmt.Sprintf("مرحلهٔ %d (%s): %d از %d ماند", i+1, s.Name, s.Kept, s.In))
	}
	return jalali.FaDigits(strings.Join(parts, "، "))
}

// SyncDefinitions makes the scenarios table follow the code: a missing scenario is created
// (inactive, unless it is a demo) with its default settings; an existing one gets its name,
// description and query snapshot updated (a new version) when the code changed them.
// Settings the admin owns (active, priority, schedule, thresholds, script, deadline) are never touched.
func (e *Engine) SyncDefinitions(ctx context.Context) error {
	rows, err := e.St.Scenarios(ctx)
	if err != nil {
		return err
	}
	byCode := map[string]store.Scenario{}
	for _, r := range rows {
		byCode[r.Code] = r
	}
	for _, d := range e.Defs.All() {
		cand, rech := d.Snapshot()
		x, exists := byCode[d.Code]
		if !exists {
			pj, _ := json.Marshal(d.DefaultParams())
			x = store.Scenario{Code: d.Code, Name: d.Name, Description: d.Description, Priority: d.Priority, Active: d.StartActive,
				CandidateSQL: cand, RecheckSQL: rech, ParamsJSON: string(pj), ScheduleKind: d.ScheduleKind, ScheduleTime: d.ScheduleTime,
				ScheduleDay: d.ScheduleDay, CallScript: d.CallScript, SignalTTLDays: d.SignalTTLDays, AutoResolveMissing: d.AutoResolveMissing}
		} else if x.Name == d.Name && x.Description == d.Description && x.CandidateSQL == cand && x.RecheckSQL == rech {
			continue
		} else {
			x.Name, x.Description, x.CandidateSQL, x.RecheckSQL = d.Name, d.Description, cand, rech
		}
		snap, _ := json.Marshal(x)
		if _, err := e.St.SaveScenario(ctx, x, 0, string(snap)); err != nil {
			return fmt.Errorf("sync scenario %s: %w", d.Code, err)
		}
		if e.Log != nil {
			e.Log.Info("scenario synced from code", "code", d.Code, "created", !exists)
		}
	}
	return nil
}

// Summarize turns a reason's stored evidence into the readable lines its scenario defines
// (nil when the scenario has no summary or the evidence is empty).
func (e *Engine) Summarize(code string, ev Evidence) []scenarios.Line {
	d := e.Defs.Get(code)
	if d == nil || d.Summary == nil || len(ev.Rows) == 0 {
		return nil
	}
	v := scenarios.Values{}
	for i, c := range ev.Columns {
		if i < len(ev.Rows[0]) {
			v[c] = ev.Rows[0][i]
		}
	}
	return d.Summary(v)
}
