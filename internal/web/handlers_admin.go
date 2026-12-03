package web

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"htcrm/internal/auth"
	"htcrm/internal/scheduler"
	"htcrm/internal/sources"
	"htcrm/internal/sqlguard"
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
	srcs, _ := s.St.Sources(ctx)
	names := map[int64]string{}
	for _, x := range srcs {
		names[x.ID] = x.Name
	}
	v.D["Scenarios"] = scs
	v.D["LastRun"] = last
	v.D["SourceNames"] = names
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

func (s *Server) scenarioEdit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := s.view(r, w, "ویرایش سناریو", "admin/scenarios")
	sc := &store.Scenario{Priority: 100, ScheduleKind: "manual", ScheduleTime: "10:00", ScheduleDay: 15, AutoResolveMissing: true, ParamsJSON: "{}"}
	if id := pathID(r); id > 0 {
		x, err := s.St.Scenario(ctx, id)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		sc = x
		revs, _ := s.St.ScenarioRevisions(ctx, id)
		runs, _ := s.St.Runs(ctx, id, 20)
		v.D["Revisions"] = revs
		v.D["Runs"] = runs
	}
	s.scenarioForm(w, r, v, sc)
}

func (s *Server) scenarioForm(w http.ResponseWriter, r *http.Request, v *View, sc *store.Scenario) {
	srcs, err := s.St.Sources(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["S"] = sc
	v.D["Sources"] = srcs
	v.D["CandidateParams"] = sqlguard.Names(sc.CandidateSQL)
	v.D["RecheckParams"] = sqlguard.Names(sc.RecheckSQL)
	s.render(w, "scenario", v)
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,32}$`)

func (s *Server) scenarioFromForm(r *http.Request) (*store.Scenario, error) {
	sc := &store.Scenario{
		ID:                 int64(formInt(r, "id", 0)),
		Code:               strings.TrimSpace(r.FormValue("code")),
		Name:               strings.TrimSpace(r.FormValue("name")),
		Description:        strings.TrimSpace(r.FormValue("description")),
		Priority:           formInt(r, "priority", 100),
		Active:             r.FormValue("active") == "1",
		CandidateSQL:       strings.TrimSpace(r.FormValue("candidate_sql")),
		RecheckSQL:         strings.TrimSpace(r.FormValue("recheck_sql")),
		ParamsJSON:         strings.TrimSpace(r.FormValue("params_json")),
		ScheduleKind:       r.FormValue("schedule_kind"),
		ScheduleTime:       strings.TrimSpace(latinDigits(r.FormValue("schedule_time"))),
		ScheduleDay:        formInt(r, "schedule_day", 15),
		CallScript:         strings.TrimSpace(r.FormValue("call_script")),
		SignalTTLDays:      formInt(r, "signal_ttl_days", 0),
		AutoResolveMissing: r.FormValue("auto_resolve_missing") == "1",
	}
	if src := formInt(r, "source_id", 0); src > 0 {
		sc.SourceID = sql.NullInt64{Int64: int64(src), Valid: true}
	}
	if sc.ParamsJSON == "" {
		sc.ParamsJSON = "{}"
	}
	return sc, nil
}

func validateScenario(sc *store.Scenario) error {
	if !codeRe.MatchString(sc.Code) {
		return fmt.Errorf("کد سناریو باید ۲ تا ۳۲ حرف لاتین، عدد، - یا _ باشد")
	}
	if sc.Name == "" {
		return fmt.Errorf("نام سناریو را بنویسید")
	}
	switch sc.ScheduleKind {
	case "manual", "daily", "monthly_jalali":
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
	var m map[string]any
	if err := json.Unmarshal([]byte(sc.ParamsJSON), &m); err != nil {
		return fmt.Errorf("پارامترها JSON معتبر نیستند (نمونه: {\"min_balance\": 1000000})")
	}
	if sc.CandidateSQL == "" {
		return fmt.Errorf("کوئری ساخت لیست الزامی است")
	}
	if err := sqlguard.Validate(sc.CandidateSQL); err != nil {
		return fmt.Errorf("کوئری ساخت لیست: %w", err)
	}
	if sc.RecheckSQL != "" {
		if err := sqlguard.Validate(sc.RecheckSQL); err != nil {
			return fmt.Errorf("کوئری بازبینی: %w", err)
		}
		hasSeller := false
		for _, n := range sqlguard.Names(sc.RecheckSQL) {
			if n == "seller_id" {
				hasSeller = true
			}
		}
		if !hasSeller {
			return fmt.Errorf("کوئری بازبینی باید پارامتر :seller_id داشته باشد")
		}
	}
	if sc.Active && !sc.SourceID.Valid {
		return fmt.Errorf("سناریوی فعال باید منبع داده داشته باشد")
	}
	return nil
}

func (s *Server) scenarioSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sc, _ := s.scenarioFromForm(r)
	action := r.FormValue("action")
	v := s.view(r, w, "ویرایش سناریو", "admin/scenarios")
	if sc.ID > 0 {
		revs, _ := s.St.ScenarioRevisions(ctx, sc.ID)
		runs, _ := s.St.Runs(ctx, sc.ID, 20)
		v.D["Revisions"] = revs
		v.D["Runs"] = runs
	}
	if err := validateScenario(sc); err != nil {
		v.Err = err.Error()
		s.scenarioForm(w, r, v, sc)
		return
	}
	switch action {
	case "test", "test_recheck":
		recheck := action == "test_recheck"
		sellerID := int64(formInt(r, "test_seller_id", 0))
		if recheck && (sc.RecheckSQL == "" || sellerID <= 0) {
			v.Err = "برای تست بازبینی، کوئری بازبینی و یک seller_id نمونه لازم است"
			s.scenarioForm(w, r, v, sc)
			return
		}
		res, err := s.E.DryRun(ctx, sc, recheck, sellerID)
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
		v.D["TestKind"] = action
		s.scenarioForm(w, r, v, sc)
		return
	}
	snap, _ := json.Marshal(sc)
	id, err := s.St.SaveScenario(ctx, *sc, userOf(r).ID, string(snap))
	if err != nil {
		if strings.Contains(err.Error(), "Duplicate") {
			v.Err = "این کد سناریو قبلاً استفاده شده است"
			s.scenarioForm(w, r, v, sc)
			return
		}
		s.fail(w, r, err)
		return
	}
	s.St.Audit(ctx, nil, userOf(r).ID, "scenario.save", "scenario", sc.Code, "")
	if _, err := s.E.Replan(ctx); err != nil {
		s.Log.Error("replan after scenario save", "err", err)
	}
	s.redirectMsg(w, r, fmt.Sprintf("/admin/scenarios/%d", id), "سناریو ذخیره شد", "")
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
