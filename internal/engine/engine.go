// Package engine implements the business flows: building lists from scenario queries,
// planning calls against daily capacity, reviewing a case, and recording call results.
package engine

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"htcrm/internal/planner"
	"htcrm/internal/policy"
	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// Engine ties the store, the source executor and the business rules together.
type Engine struct {
	St  *store.Store
	Ex  *sources.Executor
	TZ  *time.Location
	Log *slog.Logger
	// Defs are the scenarios defined in code (internal/scenarios).
	Defs   *scenarios.Registry
	planMu sync.Mutex
}

// New creates an engine with the production scenario set (no demo scenarios).
func New(st *store.Store, ex *sources.Executor, tz *time.Location, log *slog.Logger) *Engine {
	return &Engine{St: st, Ex: ex, TZ: tz, Log: log, Defs: scenarios.Default(false)}
}

// NowLocal is the current time in the business time zone.
func (e *Engine) NowLocal() time.Time { return time.Now().In(e.TZ) }

// Today is the current calendar day in the business time zone.
func (e *Engine) Today() time.Time { return planner.Day(e.NowLocal()) }

// local converts a stored UTC timestamp to the business time zone (so its calendar day is the Tehran day).
func (e *Engine) local(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	l := t.In(e.TZ)
	return &l
}

// Calendar loads the capacity template and overrides.
func (e *Engine) Calendar(ctx context.Context) (planner.Calendar, error) {
	var cal planner.Calendar
	tpl, err := e.St.CapacityTemplate(ctx)
	if err != nil {
		return cal, err
	}
	for i, d := range tpl {
		cal.Template[i] = planner.DayCfg{Working: d.Working, Capacity: d.Capacity}
	}
	ovs, err := e.St.CapacityOverrides(ctx, e.Today().AddDate(0, 0, -7))
	if err != nil {
		return cal, err
	}
	cal.Overrides = map[string]int{}
	for _, o := range ovs {
		cal.Overrides[planner.DateKey(o.Day)] = o.Capacity
	}
	return cal, nil
}

// ---------- planning ----------

// PlanSummary describes the outcome of a planning pass.
type PlanSummary struct {
	RolledOver int64
	Planned    int
	Backlog    int
	Unpinned   int
}

// Replan rolls missed tasks over as overdue and re-plans every pending task from today on.
func (e *Engine) Replan(ctx context.Context) (PlanSummary, error) {
	e.planMu.Lock()
	defer e.planMu.Unlock()
	release, err := e.St.Lock(ctx, "ht_plan", 15*time.Second)
	if err != nil {
		return PlanSummary{}, err
	}
	defer release()

	var sum PlanSummary
	today := e.Today()
	if sum.RolledOver, err = store.Rollover(ctx, e.St.DB, today); err != nil {
		return sum, err
	}
	cal, err := e.Calendar(ctx)
	if err != nil {
		return sum, err
	}
	used, err := store.CasesHandledOnDay(ctx, e.St.DB, today)
	if err != nil {
		return sum, err
	}
	rows, err := store.PlanRows(ctx, e.St.DB)
	if err != nil {
		return sum, err
	}
	calledToday, err := store.TasksCalledOnDay(ctx, e.St.DB, today)
	if err != nil {
		return sum, err
	}
	tasks := make([]planner.Task, 0, len(rows))
	byID := map[int64]store.PlanRow{}
	for _, r := range rows {
		byID[r.TaskID] = r
		t := planner.Task{ID: r.TaskID, Priority: r.Priority, CaseCreated: r.CaseCreated, Overdue: r.Overdue,
			OverdueSince: r.OverdueSince, NotBefore: r.NotBefore, CalledToday: calledToday[r.TaskID]}
		if r.Pinned && !r.PlannedDate.IsZero() {
			t.Pinned, t.PinnedDate = true, r.PlannedDate
		}
		tasks = append(tasks, t)
	}
	horizon := e.St.SettingInt(ctx, "planning_horizon_days", 10)
	res := planner.Plan(planner.Input{Today: today, Cal: cal, UsedToday: used, Horizon: horizon, Tasks: tasks})
	unpinned := map[int64]bool{}
	for _, id := range res.Unpinned {
		unpinned[id] = true
	}

	err = e.St.Tx(ctx, func(tx *sql.Tx) error {
		for _, r := range rows {
			newDay := res.Planned[r.TaskID] // zero = backlog
			newPinned := r.Pinned && !unpinned[r.TaskID] && !r.PlannedDate.IsZero()
			if unpinned[r.TaskID] {
				if err := store.SetTaskNotBefore(ctx, tx, r.TaskID, r.PlannedDate); err != nil {
					return err
				}
			}
			if newDay.Equal(r.PlannedDate) && newPinned == r.Pinned {
				continue
			}
			if err := store.SetTaskPlan(ctx, tx, r.TaskID, newDay, newPinned); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return sum, err
	}
	sum.Planned, sum.Backlog, sum.Unpinned = len(res.Planned), len(res.Backlog), len(res.Unpinned)
	return sum, nil
}

// ---------- list building ----------

// Params builds the parameter map for a scenario query.
// Built-ins: :as_of (Tehran "YYYY-MM-DD HH:MM:SS"), :as_of_utc, :list_day / :today (Tehran "YYYY-MM-DD").
// Scenario parameters (params_json, falling back to the code definition's defaults) are added on top
// and may not override built-ins.
func (e *Engine) Params(sc *store.Scenario, asOf time.Time) (map[string]any, error) {
	p := map[string]any{}
	if strings.TrimSpace(sc.ParamsJSON) != "" {
		if err := json.Unmarshal([]byte(sc.ParamsJSON), &p); err != nil {
			return nil, fmt.Errorf("پارامترهای سناریو JSON معتبر نیستند: %w", err)
		}
	}
	if d := e.Defs.Get(sc.Code); d != nil {
		for k, v := range d.DefaultParams() {
			if _, set := p[k]; !set {
				p[k] = v
			}
		}
	}
	for k, v := range p {
		switch v.(type) {
		case string, float64, int64, bool, nil:
		default:
			return nil, fmt.Errorf("پارامتر %s باید عدد، متن یا بولین باشد", k)
		}
		if f, ok := v.(float64); ok && f == float64(int64(f)) {
			p[k] = int64(f)
		}
	}
	local := asOf.In(e.TZ)
	builtins := map[string]any{
		"as_of":     local.Format("2006-01-02 15:04:05"),
		"as_of_utc": asOf.UTC().Format("2006-01-02 15:04:05"),
		"list_day":  local.Format("2006-01-02"),
		"today":     local.Format("2006-01-02"),
	}
	for _, k := range []string{"seller_id", "detected_day", "first_detected_day"} {
		if _, clash := p[k]; clash {
			return nil, fmt.Errorf("نام پارامتر %s رزرو شده است", k)
		}
	}
	for k, v := range builtins {
		if _, clash := p[k]; clash {
			return nil, fmt.Errorf("نام پارامتر %s رزرو شده است", k)
		}
		p[k] = v
	}
	return p, nil
}

// AddRecheckParams adds the recheck built-ins for one reason:
//   - :seller_id
//   - :detected_day: Tehran day the scenario last flagged this seller (its latest list run),
//   - :first_detected_day: Tehran day it first flagged the seller for this reason.
//
// They let a recheck keep the comparison anchored to the day the problem was found
// (e.g. CALL-08's "previous 30 days") while :list_day / :as_of move to the recheck moment.
func (e *Engine) AddRecheckParams(p map[string]any, sellerID int64, firstSeen, lastSeen time.Time) {
	p["seller_id"] = sellerID
	p["first_detected_day"] = firstSeen.In(e.TZ).Format("2006-01-02")
	p["detected_day"] = lastSeen.In(e.TZ).Format("2006-01-02")
}

// RunScenario executes a scenario query and turns its rows into signals, cases and tasks.
func (e *Engine) RunScenario(ctx context.Context, scenarioID int64, trigger string, userID int64) (*store.Run, error) {
	return e.runScenario(ctx, scenarioID, trigger, userID, nil)
}

func (e *Engine) RunSnapshot(ctx context.Context, scenarioID int64, snapshot ScenarioSnapshot) (*store.Run, error) {
	return e.runScenario(ctx, scenarioID, "manual", 0, &snapshot)
}

// TriggerIngest marks runs imported through the daily intake API or the admin upload.
const TriggerIngest = "ingest"

// IngestSnapshot imports a snapshot sent by the laptop collector (or uploaded by an admin).
func (e *Engine) IngestSnapshot(ctx context.Context, scenarioID int64, snapshot ScenarioSnapshot, userID int64) (*store.Run, error) {
	return e.runScenario(ctx, scenarioID, TriggerIngest, userID, &snapshot)
}

func (e *Engine) runScenario(ctx context.Context, scenarioID int64, trigger string, userID int64, snapshot *ScenarioSnapshot) (*store.Run, error) {
	sc, err := e.St.Scenario(ctx, scenarioID)
	if err != nil {
		return nil, err
	}
	def, err := e.Def(sc)
	if err != nil {
		return nil, err
	}
	release, err := e.St.Lock(ctx, fmt.Sprintf("ht_run_%d", sc.ID), 0)
	if err != nil {
		return nil, fmt.Errorf("اجرای دیگری از این سناریو در جریان است")
	}
	defer release()

	asOf := e.NowLocal()
	if snapshot != nil {
		if err := snapshot.validate(sc, def, asOf); err != nil {
			return nil, err
		}
		asOf = snapshot.AsOf
	}
	runID, err := e.St.CreateRun(ctx, sc.ID, sc.Version, trigger, asOf, userID)
	if err != nil {
		return nil, err
	}
	run := &store.Run{ID: runID, ScenarioID: sc.ID, ScenarioCode: sc.Code, TriggerKind: trigger, Status: "running"}
	fail := func(status string, err error) (*store.Run, error) {
		run.Status = status
		run.Error = sql.NullString{String: err.Error(), Valid: true}
		if ferr := e.St.FinishRun(context.Background(), *run); ferr != nil {
			e.Log.Error("finish run", "err", ferr)
		}
		e.Log.Warn("scenario run failed", "scenario", sc.Code, "run", runID, "err", err)
		return run, err
	}

	var res *sources.Result
	var steps []StepStat
	if snapshot == nil {
		params, err := e.Params(sc, asOf)
		if err != nil {
			return fail("failed", err)
		}
		res, steps, err = e.Collect(ctx, def, params, sources.PurposeRun)
		if err != nil && trigger == "schedule" && errors.Is(err, sources.ErrBusy) {
			// The source is protecting itself right now; a later tick retries. Not a failed attempt.
			return fail(store.RunBusy, err)
		}
		if errors.Is(err, ErrTruncated) {
			if res != nil {
				run.RowsReturned = len(res.Rows)
			}
			return fail("truncated", errors.New(strings.TrimPrefix(err.Error(), ErrTruncated.Error()+": ")))
		}
		if err != nil {
			return fail("failed", err)
		}
	} else {
		res, steps = &snapshot.Result, snapshot.Steps
	}
	run.RowsReturned = len(res.Rows)
	var cc *ContactConfig
	if snapshot == nil {
		cc, err = e.Contacts(ctx)
		if err != nil {
			return fail("failed", err)
		}
	}
	batches, gst, err := GroupBySeller(res, cc == nil && (snapshot == nil || snapshot.Profiles == nil))
	if err != nil {
		return fail("failed", err)
	}
	run.SellersCount = len(batches)

	// Contact enrichment: look up only sellers whose profile is missing or stale, before anything is
	// imported. If the lookup fails, nothing is imported (no call may exist without its numbers).
	var profiles map[int64]store.SellerProfile
	var fetched int
	if snapshot != nil && snapshot.Profiles != nil {
		got, err := ParseProfiles(snapshot.Profiles)
		if err != nil {
			return fail("failed", fmt.Errorf("اطلاعات تماس همراه ورودی: %w؛ هیچ داده‌ای وارد نشد", err))
		}
		profiles = map[int64]store.SellerProfile{}
		for _, b := range batches {
			p, ok := got[b.SellerID]
			if !ok {
				p = store.SellerProfile{SellerID: b.SellerID}
			}
			profiles[b.SellerID] = p
		}
		fetched = len(profiles)
	}
	if cc != nil && len(batches) > 0 {
		ids := make([]int64, len(batches))
		for i, b := range batches {
			ids[i] = b.SellerID
		}
		need, err := e.St.SellersNeedingProfile(ctx, ids, cc.RefreshDays)
		if err != nil {
			return fail("failed", err)
		}
		if len(need) > 0 {
			profiles, _, err = e.FetchProfiles(ctx, cc, need, sources.PurposeContacts)
			if err != nil {
				return fail("failed", fmt.Errorf("%w؛ هیچ داده‌ای وارد نشد", err))
			}
			fetched = len(need)
		}
	}

	cd := policy.Cooldown{
		SuccessDays:     e.St.SettingInt(ctx, "success_cooldown_days", 14),
		UnreachableDays: e.St.SettingInt(ctx, "unreachable_cooldown_days", 7),
	}
	today := e.Today()
	resolveSkipped := 0

	err = e.St.Tx(ctx, func(tx *sql.Tx) error {
		for _, b := range batches {
			if err := store.UpsertSeller(ctx, tx, store.Seller{ID: b.SellerID, Name: b.Name, Phone: b.Phone, Segment: b.Segment}); err != nil {
				return err
			}
			if p, ok := profiles[b.SellerID]; ok {
				if err := store.SaveProfile(ctx, tx, p); err != nil {
					return err
				}
			}
			// Lock order everywhere: case first, then signals.
			openCase, err := store.OpenCaseForUpdate(ctx, tx, b.SellerID)
			if err != nil {
				return err
			}
			sig, err := store.ActiveSignalForUpdate(ctx, tx, b.SellerID, sc.ID)
			if err != nil {
				return err
			}
			status, note, caseID := store.SigOpen, "", int64(0)
			if openCase != nil {
				caseID = openCase.ID
			} else {
				ls, lu, err := store.SellerContact(ctx, tx, b.SellerID)
				if err != nil {
					return err
				}
				sup := policy.CheckSuppression(policy.Contact{LastSuccess: e.local(ls), LastUnreachable: e.local(lu)}, cd, today)
				if sup.Suppressed {
					status, note = store.SigSuppressed, sup.Note
				} else {
					if caseID, err = store.CreateCase(ctx, tx, b.SellerID); err != nil {
						return err
					}
					run.CasesNew++
				}
			}
			if sig == nil {
				if _, err := store.InsertSignal(ctx, tx, b.SellerID, sc.ID, runID, b.Evidence, status, note, caseID); err != nil {
					return err
				}
				run.SignalsNew++
			} else {
				if status == store.SigOpen {
					if sig.Status == store.SigSuppressed {
						note = "دورهٔ عدم تماس تمام شد و وارد صف تماس شد"
					} else {
						note = sig.Note
					}
				}
				if err := store.TouchSignal(ctx, tx, sig.ID, runID, b.Evidence, status, note, caseID); err != nil {
					return err
				}
				run.SignalsUpdated++
			}
			if status == store.SigSuppressed {
				run.SignalsSuppressed++
			}
			if caseID != 0 {
				if err := store.RecomputeCasePrimary(ctx, tx, caseID); err != nil {
					return err
				}
			}
		}
		if sc.AutoResolveMissing {
			stale, err := store.ActiveSignalsNotSeen(ctx, tx, sc.ID, runID)
			if err != nil {
				return err
			}
			if len(batches) == 0 && len(stale) > 0 {
				// An empty list while reasons are open is more likely a lagging or empty source than every
				// seller recovering at once: keep the reasons and say so on the run.
				resolveSkipped = len(stale)
				stale = nil
			}
			for _, s := range stale {
				if err := store.CloseSignal(ctx, tx, s.ID, store.SigResolved, fmt.Sprintf("در اجرای #%d دیگر شرط این سناریو را نداشت", runID)); err != nil {
					return err
				}
				run.SignalsResolved++
				if s.CaseID.Valid {
					if _, err := store.CloseCaseIfEmpty(ctx, tx, s.CaseID.Int64, store.OutResolved, "همهٔ دلیل‌های تماس پیش از تماس برطرف شد", 0); err != nil {
						return err
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return fail("failed", fmt.Errorf("خطا هنگام ثبت نتیجه: %w", err))
	}
	run.Status = "success"
	var notes []string
	if snapshot != nil {
		if trigger == TriggerIngest {
			notes = append(notes, "ورودی روزانه از رسید "+snapshot.Receipt)
		} else {
			notes = append(notes, "ورود محلی از رسید "+snapshot.Receipt)
		}
	}
	if sn := StepNotes(steps); sn != "" {
		notes = append(notes, sn)
	}
	if gst.Skipped > 0 {
		notes = append(notes, fmt.Sprintf("%d ردیف بدون seller_id معتبر کنار گذاشته شد", gst.Skipped))
	}
	if resolveSkipped > 0 {
		notes = append(notes, fmt.Sprintf("خروجی خالی بود؛ برطرف‌شدن خودکار %d دلیل باز انجام نشد (منبع را بررسی کنید)", resolveSkipped))
	}
	pushed := snapshot != nil && snapshot.Profiles != nil
	if cc != nil || pushed {
		src := "ورودی روزانه"
		if cc != nil {
			src = cc.Source.Name
		}
		if fetched > 0 {
			nf := 0
			for _, p := range profiles {
				if !p.Found {
					nf++
				}
			}
			notes = append(notes, fmt.Sprintf("اطلاعات تماس %d سلر از %s گرفته شد", fetched, src))
			if nf > 0 {
				notes = append(notes, fmt.Sprintf("%d سلر در دیتابیس سلرها پیدا نشد", nf))
			}
		}
		ids := make([]int64, len(batches))
		for i, b := range batches {
			ids[i] = b.SellerID
		}
		if n, err := e.St.CountWithoutPhone(ctx, ids); err == nil && n > 0 {
			notes = append(notes, fmt.Sprintf("%d سلر هیچ شمارهٔ تماسی ندارد", n))
		}
	} else if gst.NoPhone > 0 {
		notes = append(notes, fmt.Sprintf("%d سلر بدون شمارهٔ تماس وارد شد", gst.NoPhone))
	}
	if len(notes) > 0 {
		run.Error = sql.NullString{String: strings.Join(notes, "؛ "), Valid: true}
	}
	if err := e.St.FinishRun(ctx, *run); err != nil {
		return run, err
	}
	e.St.Audit(ctx, nil, userID, "scenario.run", "scenario", sc.Code, fmt.Sprintf("run=%d rows=%d sellers=%d new_cases=%d", runID, run.RowsReturned, run.SellersCount, run.CasesNew))
	if _, err := e.Replan(ctx); err != nil {
		e.Log.Error("replan after run", "err", err)
	}
	return run, nil
}

// DryRun runs a scenario's queries with the given (possibly unsaved) settings and returns the rows
// without importing: all steps merged, or the recheck query for one seller.
func (e *Engine) DryRun(ctx context.Context, sc *store.Scenario, recheck bool, sellerID int64) (*sources.Result, []StepStat, error) {
	def, err := e.Def(sc)
	if err != nil {
		return nil, nil, err
	}
	params, err := e.Params(sc, time.Now())
	if err != nil {
		return nil, nil, err
	}
	if recheck {
		if def.Recheck == nil {
			return nil, nil, errors.New("این سناریو کوئری بازبینی ندارد")
		}
		src, err := e.RoleSource(ctx, def.Recheck.Role)
		if err != nil {
			return nil, nil, err
		}
		// Use the seller's real detection days for this scenario when there are any; otherwise today.
		first, last := time.Now(), time.Now()
		if sc.ID > 0 {
			if sg, err := e.St.LatestSignal(ctx, sellerID, sc.ID); err == nil {
				first, last = sg.FirstSeenAt, sg.LastSeenAt
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, nil, err
			}
		}
		e.AddRecheckParams(params, sellerID, first, last)
		res, err := e.Ex.Query(ctx, src, def.Recheck.SQL(), params, sources.PurposeTest)
		return res, nil, err
	}
	res, stats, err := e.Collect(ctx, def, params, sources.PurposeTest)
	if err != nil {
		return res, stats, err
	}
	cc, err := e.Contacts(ctx)
	if err != nil {
		return res, stats, err
	}
	if err := CheckColumns(res.Columns, cc == nil); err != nil {
		return res, stats, fmt.Errorf("کوئری اجرا شد ولی %w", err)
	}
	return res, stats, nil
}

// ---------- review ----------

// ReviewLine is the outcome of reviewing one reason.
type ReviewLine struct {
	Code    string
	Outcome string // resolved | still | skipped | error
	Message string
}

// Review re-checks every open reason of a case with its scenario's recheck query.
// Reasons that no longer hold are resolved automatically; when none is left, the case closes.
func (e *Engine) Review(ctx context.Context, caseID, userID int64, userName string) ([]ReviewLine, bool, error) {
	c, err := e.St.Case(ctx, caseID)
	if err != nil {
		return nil, false, err
	}
	if c.Status != "open" {
		return nil, false, errors.New("این پرونده باز نیست")
	}
	sigs, err := e.St.SignalsOfCase(ctx, caseID, true)
	if err != nil {
		return nil, false, err
	}
	cacheMin := e.St.SettingInt(ctx, "recheck_cache_minutes", 10)
	var lines []ReviewLine
	resolved := 0
	for _, sg := range sigs {
		if sg.LastReviewAt.Valid && time.Since(sg.LastReviewAt.Time) < time.Duration(cacheMin)*time.Minute {
			lines = append(lines, ReviewLine{sg.ScenarioCode, "skipped",
				fmt.Sprintf("کمتر از %d دقیقه پیش بازبینی شده؛ نتیجهٔ قبلی معتبر است", cacheMin)})
			continue
		}
		sc, err := e.St.Scenario(ctx, sg.ScenarioID)
		if err != nil {
			return lines, false, err
		}
		def := e.Defs.Get(sc.Code)
		if def == nil || def.Recheck == nil {
			lines = append(lines, ReviewLine{sg.ScenarioCode, "skipped", "برای این سناریو کوئری بازبینی تعریف نشده است"})
			continue
		}
		src, err := e.RoleSource(ctx, def.Recheck.Role)
		if err != nil {
			lines = append(lines, ReviewLine{sg.ScenarioCode, "error", err.Error()})
			continue
		}
		params, err := e.Params(sc, time.Now())
		if err != nil {
			lines = append(lines, ReviewLine{sg.ScenarioCode, "error", err.Error()})
			continue
		}
		e.AddRecheckParams(params, sg.SellerID, sg.FirstSeenAt, sg.LastSeenAt)
		res, err := e.Ex.Query(ctx, src, def.Recheck.SQL(), params, sources.PurposeRecheck)
		if err != nil {
			lines = append(lines, ReviewLine{sg.ScenarioCode, "error", err.Error()})
			continue
		}
		stamp := e.NowLocal().Format("15:04")
		if len(res.Rows) == 0 {
			if err := store.CloseSignal(ctx, e.St.DB, sg.ID, store.SigResolved,
				fmt.Sprintf("بازبینی %s ساعت %s: دیگر شرط برقرار نیست", userName, stamp)); err != nil {
				return lines, false, err
			}
			lines = append(lines, ReviewLine{sg.ScenarioCode, "resolved", "شرط دیگر برقرار نیست؛ این دلیل خودکار بسته شد"})
			resolved++
			continue
		}
		ev, _ := json.Marshal(MergeEvidence(ParseEvidence(sg.Evidence), res))
		if err := store.MarkSignalReviewed(ctx, e.St.DB, sg.ID, string(ev), fmt.Sprintf("بازبینی %s ساعت %s: هنوز برقرار است", userName, stamp)); err != nil {
			return lines, false, err
		}
		lines = append(lines, ReviewLine{sg.ScenarioCode, "still", "هنوز برقرار است؛ تماس لازم است"})
	}

	closed := false
	err = e.St.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := store.CaseForUpdate(ctx, tx, caseID); err != nil {
			return err
		}
		var err error
		closed, err = store.CloseCaseIfEmpty(ctx, tx, caseID, store.OutResolved, "در بازبینی پیش از تماس، دلیلی برای تماس باقی نماند", userID)
		return err
	})
	if err != nil {
		return lines, false, err
	}
	e.St.Audit(ctx, nil, userID, "case.review", "case", fmt.Sprint(caseID), fmt.Sprintf("closed=%v", closed))
	// A resolved reason can change the case's main reason and priority even when the case stays open.
	if closed || resolved > 0 {
		if _, err := e.Replan(ctx); err != nil {
			e.Log.Error("replan after review", "err", err)
		}
	}
	return lines, closed, nil
}

func capRows(r [][]string) [][]string {
	if len(r) > MaxEvidenceRows {
		return r[:MaxEvidenceRows]
	}
	return r
}

// ---------- calls ----------

// MinSuccessNoteRunes is the minimum summary length for a successful call.
const MinSuccessNoteRunes = 15

// CallInput is the call result form.
type CallInput struct {
	CaseID     int64
	AgentID    int64
	Result     string // success | failed
	FailReason string
	Tags       []string
	Notes      string
	Step       string // policy.Step*
	PickDate   time.Time
}

// RecordCall stores a call and moves the case forward.
func (e *Engine) RecordCall(ctx context.Context, in CallInput) error {
	in.Notes = strings.TrimSpace(in.Notes)
	if in.Result != "success" && in.Result != "failed" {
		return errors.New("نتیجهٔ تماس را انتخاب کنید")
	}
	if in.Result == "success" {
		// A call is only "successful and finished" when the agent recorded what the seller said.
		if len([]rune(in.Notes)) < MinSuccessNoteRunes {
			return fmt.Errorf("تماس فقط وقتی موفق ثبت می‌شود که خلاصهٔ صحبت سلر (حداقل %d حرف) نوشته شود", MinSuccessNoteRunes)
		}
		if len(in.Tags) == 0 {
			return errors.New("برای تماس موفق حداقل یک برچسب نتیجه انتخاب کنید")
		}
		tags, err := e.St.OutcomeTags(ctx, true)
		if err != nil {
			return err
		}
		known := map[string]bool{}
		for _, t := range tags {
			known[t.Code] = true
		}
		for _, t := range in.Tags {
			if !known[t] {
				return fmt.Errorf("برچسب «%s» معتبر یا فعال نیست؛ صفحه را تازه کنید", t)
			}
		}
	}
	var fr *store.FailReason
	if in.Result == "failed" {
		reasons, err := e.St.FailReasons(ctx, true)
		if err != nil {
			return err
		}
		for i := range reasons {
			if reasons[i].Code == in.FailReason {
				fr = &reasons[i]
			}
		}
		if fr == nil {
			return errors.New("علت ناموفق بودن تماس را انتخاب کنید")
		}
	}
	cal, err := e.Calendar(ctx)
	if err != nil {
		return err
	}
	maxAttempts := e.St.SettingInt(ctx, "max_attempts", 3)
	today := e.Today()

	err = e.St.Tx(ctx, func(tx *sql.Tx) error {
		c, err := store.CaseForUpdate(ctx, tx, in.CaseID)
		if err != nil {
			return err
		}
		if c.Status != "open" {
			return errors.New("این پرونده بسته شده است؛ صفحه را تازه کنید")
		}
		task, err := store.PendingTaskForUpdate(ctx, tx, in.CaseID)
		if err != nil {
			return errors.New("این پرونده کال در انتظار ندارد")
		}
		codes, err := store.OpenSignalCodes(ctx, tx, in.CaseID)
		if err != nil {
			return err
		}
		call := store.Call{CaseID: c.ID, TaskID: task.ID, SellerID: c.SellerID, AgentID: in.AgentID, CallDay: today,
			Result: in.Result, Tags: strings.Join(in.Tags, ","), Notes: in.Notes, Reasons: codes}
		if fr != nil {
			call.FailReason = fr.Code
			call.NextStep = in.Step
			call.NextDate = in.PickDate
		}
		if _, err := store.InsertCall(ctx, tx, call); err != nil {
			return err
		}
		if err := store.MarkTaskDone(ctx, tx, task.ID); err != nil {
			return err
		}
		if in.Result == "success" {
			return store.CloseCase(ctx, tx, c.ID, store.OutSuccess, "تماس موفق", in.AgentID)
		}
		attempts, err := store.CountedFailures(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		dec, err := policy.AfterFailure(in.Step, policy.FailReason{Code: fr.Code, Close: fr.CloseCase, RetryDays: fr.RetryDays, CountsAttempt: fr.CountsAttempt},
			attempts, maxAttempts, in.PickDate, today, cal)
		if err != nil {
			return err
		}
		if dec.CloseCase {
			outcome := store.OutUnreachable
			if in.Step == policy.StepClose || fr.CloseCase {
				outcome = store.OutClosedFail
			}
			return store.CloseCase(ctx, tx, c.ID, outcome, dec.CloseNote, in.AgentID)
		}
		if dec.Pinned && !dec.SameDay {
			if err := checkPinRoom(ctx, tx, cal, dec.PinDate); err != nil {
				return err
			}
		}
		_, err = store.InsertTask(ctx, tx, c.ID, task.AttemptNo+1, dec.Pinned, dec.PinDate, dec.NotBefore)
		return err
	})
	if err != nil {
		return err
	}
	e.St.Audit(ctx, nil, in.AgentID, "call.record", "case", fmt.Sprint(in.CaseID), in.Result+" "+in.FailReason)
	// A wrong number means our stored numbers may be out of date: fetch the profile again next time.
	if in.Result == "failed" && in.FailReason == "wrong_number" {
		if c, err := e.St.Case(ctx, in.CaseID); err == nil {
			if err := e.St.MarkProfileStale(ctx, c.SellerID); err != nil {
				e.Log.Error("mark profile stale", "err", err)
			}
		}
	}
	if _, err := e.Replan(ctx); err != nil {
		e.Log.Error("replan after call", "err", err)
	}
	return nil
}

func checkPinRoom(ctx context.Context, tx *sql.Tx, cal planner.Calendar, day time.Time) error {
	n, err := store.PinnedCount(ctx, tx, day)
	if err != nil {
		return err
	}
	if capacity := cal.Capacity(day); n >= capacity {
		return fmt.Errorf("ظرفیت این روز با تماس‌های زمان‌بندی‌شدهٔ دستی پر است (%d از %d)؛ روز دیگری انتخاب کنید", n, capacity)
	}
	return nil
}

// Reschedule pins a case's pending call to a specific working day (pinned=true) or returns it to automatic planning.
func (e *Engine) Reschedule(ctx context.Context, caseID int64, day time.Time, auto bool, userID int64) error {
	cal, err := e.Calendar(ctx)
	if err != nil {
		return err
	}
	today := e.Today()
	err = e.St.Tx(ctx, func(tx *sql.Tx) error {
		task, err := store.PendingTaskForUpdate(ctx, tx, caseID)
		if err != nil {
			return errors.New("این پرونده کال در انتظار ندارد")
		}
		if auto {
			if err := store.SetTaskPlan(ctx, tx, task.ID, task.PlannedDate, false); err != nil {
				return err
			}
			return store.SetTaskNotBefore(ctx, tx, task.ID, time.Time{})
		}
		day = planner.Day(day)
		if day.Before(today) {
			return errors.New("روز گذشته را نمی‌توان انتخاب کرد")
		}
		if !cal.IsWorking(day) {
			return errors.New("روز انتخاب‌شده روز کاری نیست یا ظرفیت آن صفر است")
		}
		if !(task.Pinned && task.PlannedDate.Equal(day)) {
			if err := checkPinRoom(ctx, tx, cal, day); err != nil {
				return err
			}
		}
		return store.RepinTask(ctx, tx, task.ID, day)
	})
	if err != nil {
		return err
	}
	e.St.Audit(ctx, nil, userID, "case.reschedule", "case", fmt.Sprint(caseID), fmt.Sprintf("day=%s auto=%v", store.DateStr(day), auto))
	_, err = e.Replan(ctx)
	return err
}

// CloseCaseManually closes a case without a call (e.g. handled elsewhere).
func (e *Engine) CloseCaseManually(ctx context.Context, caseID int64, note string, userID int64) error {
	note = strings.TrimSpace(note)
	if note == "" {
		return errors.New("دلیل بستن پرونده را بنویسید")
	}
	err := e.St.Tx(ctx, func(tx *sql.Tx) error {
		c, err := store.CaseForUpdate(ctx, tx, caseID)
		if err != nil {
			return err
		}
		if c.Status != "open" {
			return errors.New("پرونده باز نیست")
		}
		return store.CloseCase(ctx, tx, caseID, store.OutCancelled, note, userID)
	})
	if err != nil {
		return err
	}
	e.St.Audit(ctx, nil, userID, "case.close", "case", fmt.Sprint(caseID), note)
	_, err = e.Replan(ctx)
	return err
}

// ---------- maintenance ----------

// Maintenance runs daily housekeeping: stale runs, signal TTL, sessions, rollover and planning.
func (e *Engine) Maintenance(ctx context.Context) error {
	if err := e.St.FailStaleRuns(ctx, 2*time.Hour); err != nil {
		return err
	}
	scs, err := e.St.Scenarios(ctx)
	if err != nil {
		return err
	}
	for _, sc := range scs {
		if sc.SignalTTLDays <= 0 {
			continue
		}
		cutoff := time.Now().AddDate(0, 0, -sc.SignalTTLDays)
		old, err := e.St.ActiveSignalsOlderThan(ctx, sc.ID, cutoff)
		if err != nil {
			return err
		}
		for _, s := range old {
			err := e.St.Tx(ctx, func(tx *sql.Tx) error {
				if s.CaseID.Valid {
					if _, err := store.CaseForUpdate(ctx, tx, s.CaseID.Int64); err != nil {
						return err
					}
				}
				if err := store.CloseSignal(ctx, tx, s.ID, store.SigExpired,
					fmt.Sprintf("مهلت %d روزهٔ این دلیل از اولین شناسایی تمام شد", sc.SignalTTLDays)); err != nil {
					return err
				}
				if s.CaseID.Valid {
					_, err := store.CloseCaseIfEmpty(ctx, tx, s.CaseID.Int64, store.OutExpired, "مهلت همهٔ دلیل‌های تماس تمام شد", 0)
					return err
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	if err := e.St.PurgeSessions(ctx); err != nil {
		return err
	}
	_, err = e.Replan(ctx)
	return err
}
