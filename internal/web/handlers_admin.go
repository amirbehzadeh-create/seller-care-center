package web

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"htcrm/internal/auth"
	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/scheduler"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// ---------- scenarios ----------

func (s *Server) scenariosPage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "سناریوهای تماس", "admin/scenarios")
	scs, err := s.St.Scenarios(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	runs, err := s.St.Runs(ctx, 0, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	last := map[int64]store.Run{}
	for _, run := range runs {
		if _, ok := last[run.ScenarioID]; !ok {
			last[run.ScenarioID] = run
		}
	}
	steps := map[string]int{}
	for _, d := range s.E.Defs.All() {
		steps[d.Code] = len(d.Steps)
	}
	v.D["Scenarios"] = scs
	v.D["LastRun"] = last
	v.D["StepCount"] = steps
	s.render(w, "scenarios", v)
}

func (s *Server) scenarioPriorities(w http.ResponseWriter, r *http.Request) {
	prio := map[int64]int{}
	for k, vals := range r.PostForm {
		if !strings.HasPrefix(k, "prio_") || len(vals) == 0 {
			continue
		}
		id, err := strconv.ParseInt(strings.TrimPrefix(k, "prio_"), 10, 64)
		if err != nil {
			continue
		}
		p, err := strconv.Atoi(strings.TrimSpace(latinDigits(vals[0])))
		if err != nil {
			s.redirectMsg(w, r, "/admin/scenarios", "", "اولویت باید عدد باشد")
			return
		}
		prio[id] = p
	}
	if err := s.St.SetScenarioPriorities(r.Context(), prio); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "scenario.priorities", "scenario", "*", fmt.Sprint(prio))
	sum, err := s.E.Replan(r.Context())
	if err != nil {
		s.redirectMsg(w, r, "/admin/scenarios", "", err.Error())
		return
	}
	s.redirectMsg(w, r, "/admin/scenarios", planMsg("اولویت‌ها ذخیره شد", sum), "")
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,32}$`)

func (s *Server) scenarioEdit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "تنظیمات سناریو", "admin/scenarios")
	sc, err := s.St.Scenario(ctx, pathID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.scenarioHistory(ctx, v, sc.ID)
	s.scenarioForm(w, r, v, sc)
}

func (s *Server) scenarioHistory(ctx context.Context, v *View, id int64) {
	revs, _ := s.St.ScenarioRevisions(ctx, id)
	runs, _ := s.St.Runs(ctx, id, 20)
	v.D["Revisions"] = revs
	v.D["Runs"] = runs
}

// paramView is one threshold input on the scenario page.
type paramView struct {
	Key, Label, Unit, Value string
}

// stepView is one (read-only) query of the scenario page.
type stepView struct {
	N                          int
	Name, Role, Source, SQL    string
	KeepText                   string
	MissingKeep, SourceMissing bool
}

func (s *Server) scenarioForm(w http.ResponseWriter, r *http.Request, v *View, sc *store.Scenario) {
	v.D["S"] = sc
	def := s.E.Defs.Get(sc.Code)
	v.D["Def"] = def
	if def != nil {
		cur := map[string]any{}
		_ = json.Unmarshal([]byte(sc.ParamsJSON), &cur)
		var ps []paramView
		for _, p := range def.Params {
			val, ok := cur[p.Key]
			if !ok {
				val = p.Default
			}
			ps = append(ps, paramView{Key: p.Key, Label: p.Label, Unit: p.Unit, Value: plainNum(val)})
		}
		v.D["Params"] = ps
		roles, _ := s.E.RoleSources(r.Context())
		srcs, _ := s.St.Sources(r.Context())
		names := map[int64]string{}
		for _, x := range srcs {
			names[x.ID] = x.Name
		}
		mk := func(n int, st scenarios.Step) stepView {
			sv := stepView{N: n, Name: st.Name, Role: scenarios.RoleLabel(st.Role), SQL: strings.TrimSpace(st.SQL()), KeepText: st.KeepText,
				MissingKeep: st.Missing == scenarios.MissingKeep}
			if id := roles[st.Role]; id > 0 && names[id] != "" {
				sv.Source = names[id]
			} else {
				sv.SourceMissing = true
			}
			return sv
		}
		var steps []stepView
		for i, st := range def.Steps {
			steps = append(steps, mk(i+1, st))
		}
		v.D["Steps"] = steps
		if def.Recheck != nil {
			rv := mk(0, *def.Recheck)
			v.D["Recheck"] = rv
		}
	}
	s.render(w, "scenario", v)
}

// plainNum renders a parameter value for an input (no exponent, latin digits).
func plainNum(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(x, 10)
	case string:
		return x
	}
	return fmt.Sprint(v)
}

// scenarioFromForm applies the editable settings of the form onto the stored scenario. Code, name,
// description and queries come from code and cannot be changed here.
func (s *Server) scenarioFromForm(r *http.Request) (*store.Scenario, error) {
	sc, err := s.St.Scenario(r.Context(), int64(formInt(r, "id", 0)))
	if err != nil {
		return nil, err
	}
	sc.Priority = formInt(r, "priority", sc.Priority)
	sc.Active = r.FormValue("active") == "1"
	sc.ScheduleKind = r.FormValue("schedule_kind")
	sc.ScheduleTime = strings.TrimSpace(latinDigits(r.FormValue("schedule_time")))
	sc.ScheduleDay = formInt(r, "schedule_day", 15)
	sc.CallScript = strings.TrimSpace(r.FormValue("call_script"))
	sc.SignalTTLDays = formInt(r, "signal_ttl_days", 0)
	sc.AutoResolveMissing = r.FormValue("auto_resolve_missing") == "1"
	if def := s.E.Defs.Get(sc.Code); def != nil {
		p := map[string]any{}
		for _, d := range def.Params {
			raw := strings.TrimSpace(strings.ReplaceAll(latinDigits(r.FormValue("param_"+d.Key)), "٫", "."))
			raw = strings.ReplaceAll(strings.ReplaceAll(raw, ",", ""), "٬", "")
			f, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return sc, fmt.Errorf("«%s» باید عدد باشد", d.Label)
			}
			p[d.Key] = f
		}
		b, _ := json.Marshal(p)
		sc.ParamsJSON = string(b)
	}
	return sc, nil
}

func validateScenario(sc *store.Scenario) error {
	switch sc.ScheduleKind {
	case "manual", "daily", "monthly_jalali", engine.ScheduleExternal, engine.ScheduleExternalMonthly:
	default:
		return fmt.Errorf("نوع زمان‌بندی نامعتبر است")
	}
	if _, _, err := scheduler.ParseHHMM(sc.ScheduleTime); err != nil {
		return err
	}
	if sc.ScheduleDay < 1 || sc.ScheduleDay > 31 {
		return fmt.Errorf("روز ماه باید بین ۱ و ۳۱ باشد")
	}
	if sc.SignalTTLDays < 0 {
		return fmt.Errorf("مهلت دلیل نمی‌تواند منفی باشد")
	}
	return nil
}

func (s *Server) scenarioSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "تنظیمات سناریو", "admin/scenarios")
	sc, err := s.scenarioFromForm(r)
	if sc == nil {
		s.fail(w, r, err)
		return
	}
	s.scenarioHistory(ctx, v, sc.ID)
	if err == nil {
		err = validateScenario(sc)
	}
	if err == nil && sc.Active && s.E.Defs.Get(sc.Code) == nil {
		err = fmt.Errorf("سناریوی %s در کد تعریف نشده است و نمی‌تواند فعال شود", sc.Code)
	}
	if err != nil {
		v.Err = err.Error()
		s.scenarioForm(w, r, v, sc)
		return
	}
	action := r.FormValue("action")
	switch action {
	case "test", "test_recheck":
		recheck := action == "test_recheck"
		sellerID := int64(formInt(r, "test_seller_id", 0))
		if recheck && sellerID <= 0 {
			v.Err = "برای تست بازبینی یک seller_id نمونه بنویسید"
			s.scenarioForm(w, r, v, sc)
			return
		}
		res, stats, err := s.E.DryRun(ctx, sc, recheck, sellerID)
		if err != nil {
			v.Err = err.Error()
		}
		if res != nil {
			rows := res.Rows
			if len(rows) > 50 {
				rows = rows[:50]
			}
			v.D["TestCols"] = res.Columns
			v.D["TestRows"] = rows
			v.D["TestTotal"] = len(res.Rows)
			v.D["TestTruncated"] = res.Truncated
			v.D["TestMs"] = res.Duration.Milliseconds()
		}
		v.D["TestSteps"] = engine.StepNotes(stats)
		v.D["TestKind"] = action
		s.scenarioForm(w, r, v, sc)
		return
	}
	snap, _ := json.Marshal(sc)
	if _, err := s.St.SaveScenario(ctx, *sc, userOf(r).ID, string(snap)); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(ctx, nil, userOf(r).ID, "scenario.save", "scenario", sc.Code, "")
	if _, err := s.E.Replan(ctx); err != nil {
		s.Log.Error("replan after scenario save", "err", err)
	}
	s.redirectMsg(w, r, fmt.Sprintf("/admin/scenarios/%d", sc.ID), "تنظیمات سناریو ذخیره شد", "")
}

func (s *Server) scenarioRun(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	run, err := s.E.RunScenario(r.Context(), id, "manual", userOf(r).ID)
	to := fmt.Sprintf("/admin/scenarios/%d", id)
	if err != nil {
		s.redirectMsg(w, r, to, "", "اجرا ناموفق: "+err.Error())
		return
	}
	s.redirectMsg(w, r, to, fmt.Sprintf("اجرا #%s انجام شد — ردیف: %s، سلر: %s، دلیل جدید: %s، به‌روزشده: %s، عدم تماس (cooldown): %s، برطرف‌شده: %s، پرونده جدید: %s",
		fa(run.ID), fa(run.RowsReturned), fa(run.SellersCount), fa(run.SignalsNew), fa(run.SignalsUpdated), fa(run.SignalsSuppressed),
		fa(run.SignalsResolved), fa(run.CasesNew)), "")
}

func (s *Server) runsPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "سابقهٔ اجرای سناریوها", "admin/runs")
	runs, err := s.St.Runs(r.Context(), 0, 200)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Runs"] = runs
	s.render(w, "runs", v)
}

// ---------- sources ----------

func (s *Server) sourcesPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "منابع داده", "admin/sources")
	srcs, err := s.St.Sources(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Sources"] = srcs
	v.D["Roles"] = s.roleViews(r.Context())
	if id := formInt(r, "edit", 0); id > 0 {
		for i := range srcs {
			if srcs[i].ID == int64(id) {
				v.D["Edit"] = &srcs[i]
			}
		}
	}
	if v.D["Edit"] == nil {
		v.D["Edit"] = &store.DataSource{Kind: "mysql", TimeoutSec: 60, MaxRows: 20000, MinIntervalSec: 300, RecheckPerMinute: 20, Active: true}
	}
	s.render(w, "sources", v)
}

// roleView is one source-role selector on the sources page.
type roleView struct {
	Key, Label, Used string
	SourceID         int64
}

// roleViews lists the roles the registered scenarios use (demo role only in demo mode).
func (s *Server) roleViews(ctx context.Context) []roleView {
	cur, _ := s.E.RoleSources(ctx)
	used := map[string][]string{}
	for _, d := range s.E.Defs.All() {
		for _, r := range d.Roles() {
			used[r] = append(used[r], d.Code)
		}
	}
	var out []roleView
	for _, r := range scenarios.RoleNames {
		if len(used[r.Key]) == 0 && cur[r.Key] == 0 {
			continue
		}
		out = append(out, roleView{Key: r.Key, Label: r.Label, Used: strings.Join(used[r.Key], "، "), SourceID: cur[r.Key]})
	}
	return out
}

func (s *Server) sourceRoles(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var changes []string
	for _, rv := range s.roleViews(ctx) {
		id := int64(formInt(r, "role_"+rv.Key, 0))
		if id == rv.SourceID {
			continue
		}
		if err := s.E.SetRoleSource(ctx, rv.Key, id); err != nil {
			s.fail(w, r, err)
			return
		}
		changes = append(changes, fmt.Sprintf("%s=%d", rv.Key, id))
	}
	if len(changes) > 0 {
		s.St.Audit(ctx, nil, userOf(r).ID, "source.roles", "settings", "scenario_source", strings.Join(changes, " "))
	}
	s.redirectMsg(w, r, "/admin/sources", "منبع نقش‌ها ذخیره شد", "")
}

func (s *Server) sourceSave(w http.ResponseWriter, r *http.Request) {
	d := store.DataSource{
		ID:               int64(formInt(r, "id", 0)),
		Name:             strings.TrimSpace(r.FormValue("name")),
		Kind:             r.FormValue("kind"),
		DSNEnv:           strings.TrimSpace(strings.ToUpper(r.FormValue("dsn_env"))),
		TimeoutSec:       formInt(r, "timeout_sec", 60),
		MaxRows:          formInt(r, "max_rows", 20000),
		MinIntervalSec:   formInt(r, "min_interval_sec", 300),
		RecheckPerMinute: formInt(r, "recheck_per_minute", 20),
		AllowedHours:     strings.TrimSpace(latinDigits(r.FormValue("allowed_hours"))),
		Active:           r.FormValue("active") == "1",
		Note:             strings.TrimSpace(r.FormValue("note")),
	}
	var problem string
	switch {
	case d.Name == "":
		problem = "نام منبع را بنویسید"
	case d.Kind != "mysql" && d.Kind != "mysql_compat":
		problem = "نوع منبع نامعتبر است"
	case !sources.EnvNamePattern.MatchString(d.DSNEnv):
		problem = "نام متغیر محیطی باید با HT_SRC_ شروع شود و فقط حروف بزرگ، عدد و _ داشته باشد"
	case d.TimeoutSec < 1 || d.TimeoutSec > 900:
		problem = "سقف زمان اجرا باید بین ۱ تا ۹۰۰ ثانیه باشد"
	case d.MaxRows < 1 || d.MaxRows > 500000:
		problem = "سقف ردیف باید بین ۱ تا ۵۰۰٬۰۰۰ باشد"
	case d.MinIntervalSec < 0:
		problem = "فاصلهٔ اجرا نمی‌تواند منفی باشد"
	case d.RecheckPerMinute < 1:
		problem = "سقف بازبینی در دقیقه باید حداقل ۱ باشد"
	}
	if problem == "" {
		if _, err := sources.InAllowedHours(d.AllowedHours, 0); err != nil {
			problem = err.Error()
		}
	}
	if problem != "" {
		s.redirectMsg(w, r, fmt.Sprintf("/admin/sources?edit=%d", d.ID), "", problem)
		return
	}
	if _, err := s.St.SaveSource(r.Context(), d); err != nil {
		if strings.Contains(err.Error(), "Duplicate") {
			s.redirectMsg(w, r, "/admin/sources", "", "نام منبع تکراری است")
			return
		}
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "source.save", "source", d.Name, d.DSNEnv)
	s.redirectMsg(w, r, "/admin/sources", "منبع داده ذخیره شد", "")
}

// ---------- lists ----------

func (s *Server) listsPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "فهرست علت‌ها و برچسب‌ها", "admin/lists")
	frs, err := s.St.FailReasons(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	tags, err := s.St.OutcomeTags(r.Context(), false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["FailReasons"] = frs
	v.D["Tags"] = tags
	s.render(w, "lists", v)
}

func (s *Server) failReasonSave(w http.ResponseWriter, r *http.Request) {
	f := store.FailReason{
		Code:          strings.TrimSpace(r.FormValue("code")),
		Label:         strings.TrimSpace(r.FormValue("label")),
		CloseCase:     r.FormValue("close_case") == "1",
		RetryDays:     formInt(r, "retry_days", 1),
		CountsAttempt: r.FormValue("counts_attempt") == "1",
		Active:        r.FormValue("active") == "1",
		Sort:          formInt(r, "sort", 100),
	}
	if !codeRe.MatchString(f.Code) || f.Label == "" || f.RetryDays < 0 {
		s.redirectMsg(w, r, "/admin/lists", "", "کد (لاتین) و عنوان الزامی است و روز تلاش مجدد نمی‌تواند منفی باشد")
		return
	}
	if err := s.St.SaveFailReason(r.Context(), f); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "failreason.save", "fail_reason", f.Code, f.Label)
	s.redirectMsg(w, r, "/admin/lists", "ذخیره شد", "")
}

func (s *Server) tagSave(w http.ResponseWriter, r *http.Request) {
	t := store.OutcomeTag{
		Code:   strings.TrimSpace(r.FormValue("code")),
		Label:  strings.TrimSpace(r.FormValue("label")),
		Active: r.FormValue("active") == "1",
		Sort:   formInt(r, "sort", 100),
	}
	if !codeRe.MatchString(t.Code) || t.Label == "" || strings.Contains(t.Code, ",") {
		s.redirectMsg(w, r, "/admin/lists", "", "کد (لاتین) و عنوان الزامی است")
		return
	}
	if err := s.St.SaveOutcomeTag(r.Context(), t); err != nil {
		s.fail(w, r, err)
		return
	}
	s.redirectMsg(w, r, "/admin/lists", "ذخیره شد", "")
}

// ---------- settings ----------

type settingDef struct {
	Key   string
	Label string
	Help  string
	Min   int
	Max   int
}

var settingDefs = []settingDef{
	{"success_cooldown_days", "دورهٔ عدم تماس پس از تماس موفق (روز)", "تا این تعداد روز پس از یک تماس موفق، برای همان سلر کال جدید ساخته نمی‌شود؛ دلیل‌های جدید ثبت می‌شوند و علت عدم تماس کنارشان نوشته می‌شود.", 0, 365},
	{"unreachable_cooldown_days", "دورهٔ عدم تماس پس از بسته‌شدن ناموفق (روز)", "وقتی پرونده به‌خاطر سقف تلاش یا علتی مثل «شماره اشتباه» بسته می‌شود.", 0, 365},
	{"max_attempts", "سقف تلاش ناموفق برای هر پرونده", "علت‌هایی که «شمارش تلاش» ندارند (مثل درخواست تماس بعدی) حساب نمی‌شوند.", 1, 20},
	{"planning_horizon_days", "افق برنامه‌ریزی (روز کاری)", "تماس‌ها تا این تعداد روز کاری آینده چیده می‌شوند؛ مازاد در فهرست «بدون روز» می‌ماند.", 1, 60},
	{"recheck_cache_minutes", "اعتبار نتیجهٔ بازبینی (دقیقه)", "بازبینی دوباره در این بازه، کوئری جدید به منبع نمی‌زند.", 0, 240},
	{"claim_minutes", "مدت رزرو پرونده هنگام باز کردن (دقیقه)", "برای جلوگیری از تماس هم‌زمان دو کارشناس با یک سلر.", 1, 240},
	{"session_hours", "مدت اعتبار ورود (ساعت)", "", 1, 168},
}

func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "تنظیمات", "admin/settings")
	set, err := s.St.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Defs"] = settingDefs
	v.D["Values"] = set
	s.render(w, "settings", v)
}

func (s *Server) settingsSave(w http.ResponseWriter, r *http.Request) {
	for _, d := range settingDefs {
		n := formInt(r, d.Key, -1)
		if n < d.Min || n > d.Max {
			s.redirectMsg(w, r, "/admin/settings", "", fmt.Sprintf("«%s» باید بین %s و %s باشد", d.Label, fa(d.Min), fa(d.Max)))
			return
		}
	}
	for _, d := range settingDefs {
		if err := s.St.SetSetting(r.Context(), d.Key, strconv.Itoa(formInt(r, d.Key, 0))); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "settings.save", "settings", "*", "")
	sum, err := s.E.Replan(r.Context())
	if err != nil {
		s.redirectMsg(w, r, "/admin/settings", "", err.Error())
		return
	}
	s.redirectMsg(w, r, "/admin/settings", planMsg("تنظیمات ذخیره شد", sum), "")
}

// ---------- users ----------

var usernameRe = regexp.MustCompile(`^[a-z0-9._-]{3,64}$`)

func (s *Server) usersPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "کاربران", "admin/users")
	us, err := s.St.Users(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Users"] = us
	s.render(w, "users", v)
}

func (s *Server) userCreate(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(strings.ToLower(r.FormValue("username")))
	if !usernameRe.MatchString(username) {
		s.redirectMsg(w, r, "/admin/users", "", "نام کاربری باید ۳ تا ۶۴ حرف کوچک لاتین، عدد، نقطه، - یا _ باشد")
		return
	}
	h, err := auth.HashPassword(r.FormValue("password"))
	if err != nil {
		s.redirectMsg(w, r, "/admin/users", "", err.Error())
		return
	}
	name := strings.TrimSpace(r.FormValue("display_name"))
	if name == "" {
		name = username
	}
	_, err = s.St.CreateUser(r.Context(), store.User{Username: username, DisplayName: name, Role: r.FormValue("role"), PasswordHash: h})
	if err != nil {
		if strings.Contains(err.Error(), "Duplicate") {
			s.redirectMsg(w, r, "/admin/users", "", "این نام کاربری وجود دارد")
			return
		}
		s.redirectMsg(w, r, "/admin/users", "", err.Error())
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "user.create", "user", username, r.FormValue("role"))
	s.redirectMsg(w, r, "/admin/users", "کاربر ساخته شد", "")
}

func (s *Server) userUpdate(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	me := userOf(r)
	active := r.FormValue("active") == "1"
	role := r.FormValue("role")
	if id == me.ID && (!active || role != store.RoleAdmin) {
		s.redirectMsg(w, r, "/admin/users", "", "نمی‌توانید نقش ادمین یا فعال بودن حساب خودتان را بردارید")
		return
	}
	if err := s.St.UpdateUser(r.Context(), id, strings.TrimSpace(r.FormValue("display_name")), role, active); err != nil {
		s.redirectMsg(w, r, "/admin/users", "", err.Error())
		return
	}
	s.St.Audit(r.Context(), nil, me.ID, "user.update", "user", fmt.Sprint(id), fmt.Sprintf("role=%s active=%v", role, active))
	s.redirectMsg(w, r, "/admin/users", "ذخیره شد", "")
}

func (s *Server) userPassword(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	h, err := auth.HashPassword(r.FormValue("password"))
	if err != nil {
		s.redirectMsg(w, r, "/admin/users", "", err.Error())
		return
	}
	if err := s.St.SetPassword(r.Context(), id, h); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "user.password_reset", "user", fmt.Sprint(id), "")
	s.redirectMsg(w, r, "/admin/users", "رمز عبور عوض شد", "")
}
