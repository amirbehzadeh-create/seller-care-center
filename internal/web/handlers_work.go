package web

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"htcrm/internal/engine"
	"htcrm/internal/jalali"
	"htcrm/internal/planner"
	"htcrm/internal/policy"
	"htcrm/internal/scenarios"
	"htcrm/internal/store"
)

// ---------- today / queue ----------

func (s *Server) todayPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "لیست تماس", "today")
	day := s.E.Today()
	if q := r.URL.Query().Get("day"); q != "" {
		if d, err := parseDay(q); err == nil {
			day = d
		}
	}
	cal, err := s.E.Calendar(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	items, err := s.St.DayQueue(ctx, day)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	done, err := store.CallsOnDay(ctx, s.St.DB, day)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	handled, err := store.CasesHandledOnDay(ctx, s.St.DB, day)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Handled"] = handled
	prev, next := day.AddDate(0, 0, -1), day.AddDate(0, 0, 1)
	for i := 0; i < 14 && !cal.IsWorking(prev); i++ {
		prev = prev.AddDate(0, 0, -1)
	}
	if n, ok := cal.AddWorkingDays(day, 1); ok {
		next = n
	}
	v.D["Day"] = day
	v.D["IsToday"] = day.Equal(s.E.Today())
	v.D["Items"] = items
	v.D["Capacity"] = cal.Capacity(day)
	v.D["Done"] = done
	v.D["Prev"] = prev
	v.D["Next"] = next
	s.render(w, "today", v)
}

// ---------- case (call screen) ----------

type openReason struct {
	Signal   store.Signal
	Evidence engine.Evidence
	Summary  []scenarios.Line
	Script   string
}

type dayOption struct {
	Day   time.Time
	Label string
	Room  int
}

// callForm is what the agent entered in the call form. After a refused submit the case page is rendered
// again with these values, so a written summary is never lost.
type callForm struct {
	Result     string
	FailReason string
	Step       string
	PickDate   string
	Notes      string
	Tags       map[string]bool
}

func callFormFrom(r *http.Request) callForm {
	f := callForm{
		Result:     r.FormValue("result"),
		FailReason: r.FormValue("fail_reason"),
		Step:       r.FormValue("step"),
		PickDate:   r.FormValue("pick_date"),
		Notes:      r.FormValue("notes"),
		Tags:       map[string]bool{},
	}
	for _, t := range r.Form["tags"] {
		f.Tags[t] = true
	}
	return f
}

func (s *Server) casePage(w http.ResponseWriter, r *http.Request) {
	s.renderCase(w, r, callForm{Step: policy.StepAuto}, "")
}

// renderCase shows the case page. A non-empty errMsg means a refused call submit: the form keeps the
// entered values and the response status is 422.
func (s *Server) renderCase(w http.ResponseWriter, r *http.Request, form callForm, errMsg string) {
	ctx := r.Context()
	id := pathID(r)
	c, err := s.St.Case(ctx, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u := userOf(r)
	v := s.view(r, w, "پرونده تماس", "today")
	if c.Status == "open" && r.URL.Query().Get("view") == "" {
		holder, err := s.St.ClaimCase(ctx, c.ID, u.ID, s.St.SettingInt(ctx, "claim_minutes", 20))
		if err != nil {
			s.fail(w, r, err)
			return
		}
		v.D["ClaimedBy"] = holder
	}
	if err := s.loadSellerHistory(r, v, c.SellerID); err != nil {
		s.fail(w, r, err)
		return
	}
	open, err := s.St.SignalsOfCase(ctx, c.ID, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var reasons []openReason
	reviewOff := len(open) > 0
	for _, sg := range open {
		sc, err := s.St.Scenario(ctx, sg.ScenarioID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if sc.ScheduleKind != engine.ScheduleExternal {
			reviewOff = false
		}
		ev := engine.ParseEvidence(sg.Evidence)
		reasons = append(reasons, openReason{Signal: sg, Evidence: ev, Summary: s.E.Summarize(sg.ScenarioCode, ev), Script: sc.CallScript})
	}
	task, _ := s.St.PendingTask(ctx, c.ID)
	frs, err := s.St.FailReasons(ctx, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tags, err := s.St.OutcomeTags(ctx, true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	days, err := s.dayOptions(r, 15)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Case"] = c
	v.D["Reasons"] = reasons
	// Data of "daily intake" scenarios comes from the laptop; the server cannot recheck it.
	v.D["ReviewOff"] = reviewOff
	v.D["Task"] = task
	v.D["FailReasons"] = frs
	v.D["Tags"] = tags
	v.D["Days"] = days
	v.D["MaxAttempts"] = s.St.SettingInt(ctx, "max_attempts", 3)
	v.D["Form"] = form
	status := http.StatusOK
	if errMsg != "" {
		v.Err = errMsg
		status = http.StatusUnprocessableEntity
	}
	s.renderStatus(w, "case", v, status)
}

// dayOptions lists upcoming working days (after today) with remaining room for manually pinned calls.
func (s *Server) dayOptions(r *http.Request, n int) ([]dayOption, error) {
	cal, err := s.E.Calendar(r.Context())
	if err != nil {
		return nil, err
	}
	start := s.E.Today().AddDate(0, 0, 1)
	var out []dayOption
	for _, d := range cal.WorkingDays(start, n) {
		pinned, err := store.PinnedCount(r.Context(), s.St.DB, d)
		if err != nil {
			return nil, err
		}
		room := cal.Capacity(d) - pinned
		out = append(out, dayOption{Day: d, Label: jalali.WeekdayName(d) + " " + fa(jalali.Format(d)), Room: room})
	}
	return out, nil
}

func (s *Server) loadSellerHistory(r *http.Request, v *View, sellerID int64) error {
	ctx := r.Context()
	sl, err := s.St.Seller(ctx, sellerID)
	if err != nil {
		sl = &store.Seller{ID: sellerID}
	}
	sigs, err := s.St.SignalsOfSeller(ctx, sellerID, 200)
	if err != nil {
		return err
	}
	calls, err := s.St.CallsOfSeller(ctx, sellerID, 200)
	if err != nil {
		return err
	}
	cases, err := s.St.CasesOfSeller(ctx, sellerID)
	if err != nil {
		return err
	}
	tags, _ := s.St.OutcomeTags(ctx, false)
	tagLabels := map[string]string{}
	for _, t := range tags {
		tagLabels[t.Code] = t.Label
	}
	phones, err := s.St.SellerPhones(ctx, sellerID)
	if err != nil {
		return err
	}
	cc, err := s.E.Contacts(ctx)
	if err != nil {
		return err
	}
	v.D["Seller"] = sl
	v.D["Phones"] = phones
	v.D["ContactsOn"] = cc != nil
	v.D["History"] = sigs
	v.D["Calls"] = calls
	v.D["Cases"] = cases
	v.D["TagLabels"] = tagLabels
	// Last successful call, to show "do not call before ..." clearly.
	for _, c := range calls {
		if c.Result == "success" {
			cd := policy.Cooldown{SuccessDays: s.St.SettingInt(ctx, "success_cooldown_days", 14)}
			t := c.CalledAt.In(s.E.TZ)
			sup := policy.CheckSuppression(policy.Contact{LastSuccess: &t}, cd, s.E.Today())
			if sup.Suppressed {
				v.D["Cooldown"] = sup.Note
			}
			break
		}
	}
	return nil
}

func (s *Server) caseReview(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	u := userOf(r)
	lines, closed, err := s.E.Review(r.Context(), id, u.ID, u.DisplayName)
	if err != nil {
		s.redirectMsg(w, r, fmt.Sprintf("/cases/%d", id), "", err.Error())
		return
	}
	var parts []string
	for _, l := range lines {
		parts = append(parts, l.Code+": "+l.Message)
	}
	msg := "نتیجهٔ بازبینی — " + strings.Join(parts, " | ")
	if closed {
		msg += " | پرونده بسته شد و نیازی به تماس نیست."
		s.redirectMsg(w, r, "/today", msg, "")
		return
	}
	s.redirectMsg(w, r, fmt.Sprintf("/cases/%d", id), msg, "")
}

func (s *Server) caseCall(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	in := engine.CallInput{
		CaseID:     id,
		AgentID:    userOf(r).ID,
		Result:     r.FormValue("result"),
		FailReason: r.FormValue("fail_reason"),
		Tags:       r.Form["tags"],
		Notes:      r.FormValue("notes"),
		Step:       r.FormValue("step"),
	}
	// On any refusal, render the page again instead of redirecting, so the summary and choices survive.
	if in.Step == policy.StepPickDate {
		d, err := parseDay(r.FormValue("pick_date"))
		if err != nil {
			s.renderCase(w, r, callFormFrom(r), err.Error())
			return
		}
		in.PickDate = d
	}
	if err := s.E.RecordCall(r.Context(), in); err != nil {
		s.renderCase(w, r, callFormFrom(r), err.Error())
		return
	}
	s.redirectMsg(w, r, "/today", "نتیجهٔ تماس ثبت شد", "")
}

func (s *Server) caseReschedule(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	auto := r.FormValue("auto") == "1"
	var day time.Time
	if !auto {
		d, err := parseDay(r.FormValue("day"))
		if err != nil {
			s.redirectMsg(w, r, fmt.Sprintf("/cases/%d", id), "", err.Error())
			return
		}
		day = d
	}
	if err := s.E.Reschedule(r.Context(), id, day, auto, userOf(r).ID); err != nil {
		s.redirectMsg(w, r, fmt.Sprintf("/cases/%d", id), "", err.Error())
		return
	}
	s.redirectMsg(w, r, fmt.Sprintf("/cases/%d?view=1", id), "زمان تماس به‌روز شد", "")
}

func (s *Server) caseClose(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	if err := s.E.CloseCaseManually(r.Context(), id, r.FormValue("note"), userOf(r).ID); err != nil {
		s.redirectMsg(w, r, fmt.Sprintf("/cases/%d", id), "", err.Error())
		return
	}
	s.redirectMsg(w, r, fmt.Sprintf("/cases/%d?view=1", id), "پرونده بسته شد", "")
}

// ---------- sellers ----------

func (s *Server) sellersPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "سلرها", "sellers")
	q := strings.TrimSpace(latinDigits(r.URL.Query().Get("q")))
	v.D["Q"] = q
	const perPage = 50
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}
	list, total, err := s.St.ListSellers(r.Context(), q, perPage, (page-1)*perPage)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["List"], v.D["Total"], v.D["Page"] = list, total, page
	if page > 1 {
		v.D["PrevURL"] = sellersURL(q, page-1)
	}
	if page*perPage < total {
		v.D["NextURL"] = sellersURL(q, page+1)
	}
	contacts, contactErr := s.E.Contacts(r.Context())
	v.D["RecoveryAvailable"] = contactErr == nil && contacts != nil && contacts.Source.Active
	v.D["RecoveryReturnPage"] = page
	s.render(w, "sellers", v)
}

func sellersURL(q string, page int) string {
	u := url.Values{}
	if q != "" {
		u.Set("q", q)
	}
	u.Set("page", strconv.Itoa(page))
	return "/sellers?" + u.Encode()
}

func (s *Server) sellerPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "سابقهٔ سلر", "sellers")
	if err := s.loadSellerHistory(r, v, pathID(r)); err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, "seller", v)
}

// ---------- plan & capacity ----------

type planDay struct {
	Day      time.Time
	Capacity int
	Planned  int
	Pinned   int
	Done     int
	Override bool
	Note     string
}

func (s *Server) planPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "برنامهٔ تماس و ظرفیت", "admin/plan")
	cal, err := s.E.Calendar(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	today := s.E.Today()
	horizon := s.St.SettingInt(ctx, "planning_horizon_days", 10)
	days := cal.WorkingDays(today, horizon)
	end := today.AddDate(0, 0, 30)
	if len(days) > 0 {
		end = days[len(days)-1]
	}
	counts, pins, err := s.St.PlannedCounts(ctx, today, end)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ovs, err := s.St.CapacityOverrides(ctx, today)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	notes := map[string]string{}
	for _, o := range ovs {
		notes[planner.DateKey(o.Day)] = o.Note
	}
	var rows []planDay
	for _, d := range days {
		k := planner.DateKey(d)
		_, isOv := cal.Overrides[k]
		pd := planDay{Day: d, Capacity: cal.Capacity(d), Planned: counts[k], Pinned: pins[k], Override: isOv, Note: notes[k]}
		if d.Equal(today) {
			pd.Done, _ = store.CasesHandledOnDay(ctx, s.St.DB, d)
		}
		rows = append(rows, pd)
	}
	tpl, err := s.St.CapacityTemplate(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	backlog, err := s.St.Backlog(ctx, 100)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	stats, err := s.St.TodayStats(ctx, today)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Days"] = rows
	v.D["Template"] = tpl
	v.D["WeekdayNames"] = []string{"شنبه", "یکشنبه", "دوشنبه", "سه‌شنبه", "چهارشنبه", "پنجشنبه", "جمعه"}
	v.D["Overrides"] = ovs
	v.D["Backlog"] = backlog
	v.D["Stats"] = stats
	v.D["Horizon"] = horizon
	s.render(w, "plan", v)
}

func (s *Server) planTemplate(w http.ResponseWriter, r *http.Request) {
	var days [7]store.CapacityDay
	for i := 0; i < 7; i++ {
		c := formInt(r, fmt.Sprintf("cap_%d", i), 0)
		if c < 0 {
			c = 0
		}
		days[i] = store.CapacityDay{Weekday: i, Working: r.FormValue(fmt.Sprintf("work_%d", i)) == "1", Capacity: c}
	}
	if err := s.St.SaveCapacityTemplate(r.Context(), days); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "capacity.template", "capacity", "template", fmt.Sprint(days))
	sum, err := s.E.Replan(r.Context())
	if err != nil {
		s.redirectMsg(w, r, "/plan", "", err.Error())
		return
	}
	s.redirectMsg(w, r, "/plan", planMsg("الگوی هفتگی ذخیره شد", sum), "")
}

func (s *Server) planOverride(w http.ResponseWriter, r *http.Request) {
	d, err := parseDay(r.FormValue("day"))
	if err != nil {
		s.redirectMsg(w, r, "/plan", "", err.Error())
		return
	}
	if d.Before(s.E.Today()) {
		s.redirectMsg(w, r, "/plan", "", "روز گذشته را نمی‌توان تغییر داد")
		return
	}
	c := formInt(r, "capacity", -1)
	if c < 0 {
		s.redirectMsg(w, r, "/plan", "", "ظرفیت را به عدد وارد کنید (۰ یعنی تعطیل)")
		return
	}
	if err := s.St.SetCapacityOverride(r.Context(), d, c, strings.TrimSpace(r.FormValue("note")), userOf(r).ID); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "capacity.override", "capacity", store.DateStr(d), strconv.Itoa(c))
	sum, err := s.E.Replan(r.Context())
	if err != nil {
		s.redirectMsg(w, r, "/plan", "", err.Error())
		return
	}
	s.redirectMsg(w, r, "/plan", planMsg("ظرفیت روز ذخیره شد", sum), "")
}

func (s *Server) planOverrideDelete(w http.ResponseWriter, r *http.Request) {
	d, err := parseDay(r.FormValue("day"))
	if err != nil {
		s.redirectMsg(w, r, "/plan", "", err.Error())
		return
	}
	if err := s.St.DeleteCapacityOverride(r.Context(), d); err != nil {
		s.fail(w, r, err)
		return
	}
	sum, err := s.E.Replan(r.Context())
	if err != nil {
		s.redirectMsg(w, r, "/plan", "", err.Error())
		return
	}
	s.redirectMsg(w, r, "/plan", planMsg("ظرفیت روز به الگوی هفتگی برگشت", sum), "")
}

func (s *Server) planReplan(w http.ResponseWriter, r *http.Request) {
	sum, err := s.E.Replan(r.Context())
	if err != nil {
		s.redirectMsg(w, r, "/plan", "", err.Error())
		return
	}
	s.redirectMsg(w, r, "/plan", planMsg("برنامه دوباره چیده شد", sum), "")
}

func planMsg(head string, sum engine.PlanSummary) string {
	m := fmt.Sprintf("%s — برنامه‌ریزی‌شده: %s، بدون روز (عقب‌مانده از افق): %s", head, fa(sum.Planned), fa(sum.Backlog))
	if sum.RolledOver > 0 {
		m += "، عقب‌افتاده‌های جدید: " + fa(sum.RolledOver)
	}
	if sum.Unpinned > 0 {
		m += "، تماس‌های دستیِ جاخورده که خودکار جابه‌جا شدند: " + fa(sum.Unpinned)
	}
	return m
}

// ---------- dashboard ----------

func (s *Server) rangeOf(r *http.Request) (time.Time, time.Time) {
	to := s.E.Today()
	from := to.AddDate(0, 0, -29)
	if d, err := parseDay(r.URL.Query().Get("from")); err == nil {
		from = d
	}
	if d, err := parseDay(r.URL.Query().Get("to")); err == nil {
		to = d
	}
	if to.Before(from) {
		from, to = to, from
	}
	return from, to
}

func (s *Server) dashboardPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "داشبورد", "dashboard")
	from, to := s.rangeOf(r)
	stats, err := s.St.TodayStats(ctx, s.E.Today())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	funnels, err := s.St.ScenarioFunnels(ctx, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	fails, err := s.St.FailReasonCounts(ctx, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	outcomes, err := s.St.CaseOutcomeCounts(ctx, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for i := range outcomes {
		outcomes[i].Label = outcomeName(outcomes[i].Label)
	}
	agents, err := s.St.AgentStats(ctx, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	daily, err := s.St.DailyCalls(ctx, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	maxDay := 0
	for _, d := range daily {
		if d.Success+d.Failed > maxDay {
			maxDay = d.Success + d.Failed
		}
	}
	rawTags, err := s.St.TagsInRange(ctx, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tagDefs, _ := s.St.OutcomeTags(ctx, false)
	labels := map[string]string{}
	for _, t := range tagDefs {
		labels[t.Code] = t.Label
	}
	tagCount := map[string]int{}
	for _, csvTags := range rawTags {
		for _, t := range strings.Split(csvTags, ",") {
			if t = strings.TrimSpace(t); t != "" {
				tagCount[t]++
			}
		}
	}
	var tags []store.LabelCount
	for code, n := range tagCount {
		l := labels[code]
		if l == "" {
			l = code
		}
		tags = append(tags, store.LabelCount{Label: l, Count: n})
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i].Count > tags[j].Count })
	suppressed, err := s.St.SuppressedSignals(ctx, 50)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["From"], v.D["To"] = from, to
	v.D["Stats"] = stats
	v.D["Funnels"] = funnels
	v.D["Fails"] = fails
	v.D["Outcomes"] = outcomes
	v.D["Agents"] = agents
	v.D["Daily"] = daily
	v.D["MaxDay"] = maxDay
	v.D["Tags"] = tags
	v.D["Suppressed"] = suppressed
	s.render(w, "dashboard", v)
}

func (s *Server) export(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	from, to := s.rangeOf(r)
	name := fmt.Sprintf("human-touch-%s-%s-%s.csv", kind, store.DateStr(from), store.DateStr(to))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Write([]byte("\xEF\xBB\xBF")) // BOM so Excel opens Persian text correctly
	cw := csv.NewWriter(w)
	err := s.St.ExportRows(r.Context(), kind, from, to, func(rec []string) error {
		for i, f := range rec {
			// Prevent spreadsheet formula injection.
			if f != "" && strings.ContainsRune("=+-@", rune(f[0])) {
				if _, err := strconv.ParseFloat(f, 64); err != nil {
					rec[i] = "'" + f
				}
			}
		}
		return cw.Write(rec)
	})
	cw.Flush()
	if err != nil {
		s.Log.Error("export", "kind", kind, "err", err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "export", "export", kind, store.DateStr(from)+".."+store.DateStr(to))
}
