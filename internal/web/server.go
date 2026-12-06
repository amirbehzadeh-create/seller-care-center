// Package web is the server-rendered RTL user interface.
package web

import (
	"context"
	"embed"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"htcrm/internal/auth"
	"htcrm/internal/engine"
	"htcrm/internal/jalali"
	"htcrm/internal/planner"
	"htcrm/internal/scheduler"
	"htcrm/internal/store"
)

//go:embed templates/*.html static/*
var assets embed.FS

// Server is the HTTP application.
type Server struct {
	E            *engine.Engine
	St           *store.Store
	Log          *slog.Logger
	CookieSecure bool
	pages        map[string]*template.Template
	limiter      *loginLimiter
}

type ctxKey int

const (
	keyUser ctxKey = iota
	keySession
)

// View is passed to every template.
type View struct {
	Title string
	Nav   string
	User  *store.User
	CSRF  string
	Flash string
	Err   string
	Today time.Time
	D     map[string]any
}

// New builds the server and parses templates.
func New(e *engine.Engine, log *slog.Logger, cookieSecure bool) (*Server, error) {
	s := &Server{E: e, St: e.St, Log: log, CookieSecure: cookieSecure, pages: map[string]*template.Template{}, limiter: newLimiter()}
	funcs := s.funcs()
	entries, err := fs.ReadDir(assets, "templates")
	if err != nil {
		return nil, err
	}
	for _, en := range entries {
		name := en.Name()
		if name == "layout.html" {
			continue
		}
		t, err := template.New("").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/"+name)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", name, err)
		}
		s.pages[strings.TrimSuffix(name, ".html")] = t
	}
	return s, nil
}

// Handler returns the router with all middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(assets, "static")
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(http.FS(static))))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.St.DB.PingContext(ctx); err != nil {
			http.Error(w, "db down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("POST /login", s.loginPost)

	agent := func(h http.HandlerFunc) http.Handler { return s.authed(store.RoleAgent, h) }
	sup := func(h http.HandlerFunc) http.Handler { return s.authed(store.RoleSupervisor, h) }
	admin := func(h http.HandlerFunc) http.Handler { return s.authed(store.RoleAdmin, h) }

	mux.Handle("POST /logout", agent(s.logout))
	mux.Handle("GET /{$}", agent(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/today", http.StatusSeeOther) }))
	mux.Handle("GET /me/password", agent(s.passwordPage))
	mux.Handle("POST /me/password", agent(s.passwordPost))

	mux.Handle("GET /today", agent(s.todayPage))
	mux.Handle("GET /cases/{id}", agent(s.casePage))
	mux.Handle("POST /cases/{id}/review", agent(s.caseReview))
	mux.Handle("POST /cases/{id}/call", agent(s.caseCall))
	mux.Handle("POST /cases/{id}/reschedule", agent(s.caseReschedule))
	mux.Handle("POST /cases/{id}/close", sup(s.caseClose))
	mux.Handle("GET /sellers", agent(s.sellersPage))
	mux.Handle("POST /sellers/recover", agent(s.sellersRecover))
	mux.Handle("GET /sellers/{id}", agent(s.sellerPage))
	mux.Handle("POST /sellers/{id}/refresh", agent(s.sellerRefresh))

	mux.Handle("GET /plan", sup(s.planPage))
	mux.Handle("POST /plan/template", sup(s.planTemplate))
	mux.Handle("POST /plan/override", sup(s.planOverride))
	mux.Handle("POST /plan/override/delete", sup(s.planOverrideDelete))
	mux.Handle("POST /plan/replan", sup(s.planReplan))
	mux.Handle("GET /dashboard", sup(s.dashboardPage))
	mux.Handle("GET /export/{kind}", sup(s.export))

	mux.Handle("GET /admin/scenarios", admin(s.scenariosPage))
	mux.Handle("POST /admin/scenarios/priorities", admin(s.scenarioPriorities))
	mux.Handle("GET /admin/scenarios/{id}", admin(s.scenarioEdit))
	mux.Handle("POST /admin/scenarios/save", admin(s.scenarioSave))
	mux.Handle("POST /admin/scenarios/{id}/run", admin(s.scenarioRun))
	mux.Handle("GET /admin/runs", sup(s.runsPage))
	mux.Handle("GET /admin/intake", admin(s.intakePage))
	mux.Handle("POST /admin/intake/tokens/create", admin(s.intakeTokenCreate))
	mux.Handle("POST /admin/intake/tokens/{id}/revoke", admin(s.intakeTokenRevoke))
	mux.Handle("POST /admin/intake/upload", admin(s.intakeUpload))
	mux.Handle("GET /api/intake/config", s.intakeAuth(s.apiIntakeConfig))
	mux.Handle("POST /api/intake/{code}", s.intakeAuth(s.apiIntake))
	mux.Handle("GET /admin/sources", admin(s.sourcesPage))
	mux.Handle("POST /admin/sources/save", admin(s.sourceSave))
	mux.Handle("POST /admin/sources/roles", admin(s.sourceRoles))
	mux.Handle("GET /admin/contacts", admin(s.contactsPage))
	mux.Handle("POST /admin/contacts", admin(s.contactsSave))
	mux.Handle("GET /admin/lists", admin(s.listsPage))
	mux.Handle("POST /admin/failreasons/save", admin(s.failReasonSave))
	mux.Handle("POST /admin/tags/save", admin(s.tagSave))
	mux.Handle("GET /admin/settings", admin(s.settingsPage))
	mux.Handle("POST /admin/settings", admin(s.settingsSave))
	mux.Handle("GET /admin/users", admin(s.usersPage))
	mux.Handle("POST /admin/users/create", admin(s.userCreate))
	mux.Handle("POST /admin/users/{id}/update", admin(s.userUpdate))
	mux.Handle("POST /admin/users/{id}/password", admin(s.userPassword))

	return s.recoverer(s.headers(mux))
}

// ---------- middleware ----------

func (s *Server) headers(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self' data:; form-action 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				s.Log.Error("panic", "path", r.URL.Path, "err", v)
				http.Error(w, "خطای داخلی", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func roleRank(r string) int {
	switch r {
	case store.RoleAdmin:
		return 3
	case store.RoleSupervisor:
		return 2
	case store.RoleAgent:
		return 1
	}
	return 0
}

const sessionCookie = "ht_session"

func (s *Server) authed(minRole string, h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(sessionCookie)
		if err != nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		ss, u, err := s.St.SessionUser(r.Context(), c.Value)
		if err != nil {
			http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if roleRank(u.Role) < roleRank(minRole) {
			http.Error(w, "دسترسی ندارید", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			if err := r.ParseMultipartForm(1 << 20); err != nil && !errors.Is(err, http.ErrNotMultipart) {
				http.Error(w, "فرم نامعتبر", http.StatusBadRequest)
				return
			}
			if r.PostFormValue("_csrf") != ss.CSRF {
				http.Error(w, "نشست فرم منقضی شده؛ صفحه را تازه کنید", http.StatusForbidden)
				return
			}
		}
		ctx := context.WithValue(r.Context(), keyUser, u)
		ctx = context.WithValue(ctx, keySession, ss)
		h(w, r.WithContext(ctx))
	})
}

func userOf(r *http.Request) *store.User {
	u, _ := r.Context().Value(keyUser).(*store.User)
	return u
}

func sessionOf(r *http.Request) *store.Session {
	s, _ := r.Context().Value(keySession).(*store.Session)
	return s
}

// ---------- rendering ----------

func (s *Server) view(r *http.Request, w http.ResponseWriter, title, nav string) *View {
	v := &View{Title: title, Nav: nav, User: userOf(r), Today: s.E.Today(), D: map[string]any{}}
	if ss := sessionOf(r); ss != nil {
		v.CSRF = ss.CSRF
	}
	if c, err := r.Cookie("ht_flash"); err == nil {
		if b, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil {
			v.Flash = string(b)
		}
		http.SetCookie(w, &http.Cookie{Name: "ht_flash", Value: "", Path: "/", MaxAge: -1})
	}
	if c, err := r.Cookie("ht_err"); err == nil {
		if b, err := base64.RawURLEncoding.DecodeString(c.Value); err == nil {
			v.Err = string(b)
		}
		http.SetCookie(w, &http.Cookie{Name: "ht_err", Value: "", Path: "/", MaxAge: -1})
	}
	// Admins see a warning on every page while a monthly scenario has missed its run.
	if v.User != nil && v.User.Role == store.RoleAdmin {
		if missed, err := scheduler.MissedMonthly(r.Context(), s.St, time.Now().In(s.E.TZ)); err == nil && len(missed) > 0 {
			v.D["MissedRuns"] = missed
		} else if err != nil {
			s.Log.Warn("missed runs check", "err", err)
		}
		if st, err := s.E.IntakeStatuses(r.Context(), intakeGraceMins); err == nil {
			var late []engine.IntakeStatus
			for _, x := range st {
				if x.Late {
					late = append(late, x)
				}
			}
			v.D["LateIntake"] = late
		} else {
			s.Log.Warn("intake status check", "err", err)
		}
	}
	return v
}

func (s *Server) render(w http.ResponseWriter, page string, v *View) {
	s.renderStatus(w, page, v, http.StatusOK)
}

func (s *Server) renderStatus(w http.ResponseWriter, page string, v *View, status int) {
	t, ok := s.pages[page]
	if !ok {
		http.Error(w, "page not found: "+page, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := t.ExecuteTemplate(w, "layout", v); err != nil {
		s.Log.Error("render", "page", page, "err", err)
	}
}

func (s *Server) redirectMsg(w http.ResponseWriter, r *http.Request, to, flash, errMsg string) {
	if flash != "" {
		http.SetCookie(w, &http.Cookie{Name: "ht_flash", Value: base64.RawURLEncoding.EncodeToString([]byte(flash)), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	if errMsg != "" {
		http.SetCookie(w, &http.Cookie{Name: "ht_err", Value: base64.RawURLEncoding.EncodeToString([]byte(errMsg)), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	http.Redirect(w, r, to, http.StatusSeeOther)
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		http.Error(w, "پیدا نشد", http.StatusNotFound)
		return
	}
	s.Log.Error("request failed", "path", r.URL.Path, "err", err)
	http.Error(w, "خطا: "+err.Error(), http.StatusInternalServerError)
}

func pathID(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id
}

func formInt(r *http.Request, k string, def int) int {
	v := strings.TrimSpace(latinDigits(r.FormValue(k)))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// ---------- template helpers ----------

// fa converts ASCII digits to Persian digits.
func fa(v any) string { return jalali.FaDigits(fmt.Sprint(v)) }

// latinDigits converts Persian/Arabic digits to ASCII.
func latinDigits(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '۰' && r <= '۹':
			b.WriteRune('0' + (r - '۰'))
		case r >= '٠' && r <= '٩':
			b.WriteRune('0' + (r - '٠'))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseDay accepts a Jalali date (1405/09/20) or a Gregorian one (2026-12-11), Persian digits allowed.
func parseDay(s string) (time.Time, error) {
	s = strings.TrimSpace(latinDigits(s))
	if s == "" {
		return time.Time{}, errors.New("تاریخ خالی است")
	}
	s = strings.ReplaceAll(s, "-", "/")
	parts := strings.Split(s, "/")
	if len(parts) != 3 {
		return time.Time{}, fmt.Errorf("تاریخ %q نامعتبر است (نمونه: ۱۴۰۵/۰۹/۲۰)", s)
	}
	y, e1 := strconv.Atoi(parts[0])
	m, e2 := strconv.Atoi(parts[1])
	d, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil || m < 1 || m > 12 || d < 1 || d > 31 {
		return time.Time{}, fmt.Errorf("تاریخ %q نامعتبر است", s)
	}
	if y > 1700 {
		t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
		if t.Day() != d {
			return time.Time{}, fmt.Errorf("تاریخ %q وجود ندارد", s)
		}
		return t, nil
	}
	t := jalali.ToTime(y, m, d)
	if yy, mm, dd := jalali.FromTime(t); yy != y || mm != m || dd != d {
		return time.Time{}, fmt.Errorf("تاریخ %q وجود ندارد", s)
	}
	return t, nil
}

func (s *Server) funcs() template.FuncMap {
	tz := s.E.TZ
	return template.FuncMap{
		"fa": fa,
		// rn turns scenario codes ("CALL-08, CALL-10") into their readable names.
		"rn":  s.reasonNames,
		"inc": func(i int) int { return i + 1 },
		"add": func(a, b int) int { return a + b },
		"jdate": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			return fa(jalali.Format(t))
		},
		"jdt": func(t time.Time) string {
			if t.IsZero() {
				return "—"
			}
			l := t.In(tz)
			return fa(jalali.Format(l) + " " + l.Format("15:04"))
		},
		"wday": func(t time.Time) string { return jalali.WeekdayName(t) },
		"dkey": planner.DateKey,
		"evidence": func(js string) engine.Evidence {
			return engine.ParseEvidence(js)
		},
		"splitTags": func(csv string) []string {
			var out []string
			for _, p := range strings.Split(csv, ",") {
				if p = strings.TrimSpace(p); p != "" {
					out = append(out, p)
				}
			}
			return out
		},
		"has": func(csv, code string) bool {
			for _, p := range strings.Split(csv, ",") {
				if strings.TrimSpace(p) == code {
					return true
				}
			}
			return false
		},
		"inAdmin": func(nav string) bool { return strings.HasPrefix(nav, "admin") },
		"isAdmin": func(u *store.User) bool { return u != nil && u.Role == store.RoleAdmin },
		"isSup":   func(u *store.User) bool { return u != nil && roleRank(u.Role) >= 2 },
		"pct": func(a, b int) string {
			if b == 0 {
				return "—"
			}
			return fa(fmt.Sprintf("%.0f٪", float64(a)*100/float64(b)))
		},
		"width": func(a, b int) int {
			if b == 0 {
				return 0
			}
			return a * 100 / b
		},
		"roleName": func(r string) string {
			switch r {
			case store.RoleAdmin:
				return "ادمین"
			case store.RoleSupervisor:
				return "سرپرست"
			case store.RoleAgent:
				return "کارشناس"
			}
			return r
		},
		"sigStatus": func(st string) string {
			switch st {
			case store.SigOpen:
				return "باز"
			case store.SigSuppressed:
				return "عدم تماس (cooldown)"
			case store.SigResolved:
				return "برطرف شد"
			case store.SigExpired:
				return "منقضی"
			case store.SigClosed:
				return "بسته با پرونده"
			}
			return st
		},
		"outcomeName": outcomeName,
		"runStatus": func(st string) string {
			switch st {
			case "success":
				return "موفق"
			case "failed":
				return "ناموفق"
			case "truncated":
				return "رد شد (بیش از سقف ردیف)"
			case "running":
				return "در حال اجرا"
			case store.RunBusy:
				return "منبع مشغول بود (دوباره تلاش می‌شود)"
			}
			return st
		},
		"nl": func(s string) template.HTML {
			return template.HTML(strings.ReplaceAll(template.HTMLEscapeString(s), "\n", "<br>"))
		},
		"phoneKind": func(k string) string {
			switch k {
			case store.PhoneRegister:
				return "شمارهٔ ثبت‌نام حساب"
			case store.PhoneOldRegister:
				return "شمارهٔ قبلی ثبت‌نام"
			case store.PhoneMobile:
				return "موبایل"
			case store.PhoneLandline:
				return "تلفن ثابت"
			case store.PhoneInternal:
				return "داخلی"
			}
			return k
		},
		"contactRole": func(r string) string {
			if l, ok := contactRoles[r]; ok {
				return l
			}
			return r
		},
		"telHref": func(p string) template.URL {
			var b strings.Builder
			for _, r := range latinDigits(p) {
				if (r >= '0' && r <= '9') || r == '+' {
					b.WriteRune(r)
				}
			}
			return template.URL("tel:" + b.String())
		},
	}
}

func outcomeName(o string) string {
	switch o {
	case store.OutSuccess:
		return "تماس موفق"
	case store.OutUnreachable:
		return "در دسترس نبود (سقف تلاش)"
	case store.OutClosedFail:
		return "بسته پس از تماس ناموفق"
	case store.OutResolved:
		return "برطرف شد پیش از تماس"
	case store.OutExpired:
		return "منقضی شد"
	case store.OutCancelled:
		return "بسته دستی"
	case "":
		return "باز"
	}
	return o
}

// ---------- login ----------

type loginLimiter struct {
	mu   sync.Mutex
	fail map[string][]time.Time
}

func newLimiter() *loginLimiter { return &loginLimiter{fail: map[string][]time.Time{}} }

func (l *loginLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	var keep []time.Time
	for _, t := range l.fail[key] {
		if time.Since(t) < 15*time.Minute {
			keep = append(keep, t)
		}
	}
	l.fail[key] = keep
	return len(keep) >= 5
}

func (l *loginLimiter) add(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fail[key] = append(l.fail[key], time.Now())
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fail, key)
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "ورود", "")
	s.render(w, "login", v)
}

func (s *Server) loginPost(w http.ResponseWriter, r *http.Request) {
	username := strings.TrimSpace(strings.ToLower(r.FormValue("username")))
	pw := r.FormValue("password")
	if s.limiter.blocked(username) {
		s.redirectMsg(w, r, "/login", "", "تلاش ناموفق زیاد بود؛ ۱۵ دقیقه بعد دوباره امتحان کنید")
		return
	}
	u, err := s.St.UserByUsername(r.Context(), username)
	if err != nil || !u.Active || !auth.CheckPassword(u.PasswordHash, pw) {
		s.limiter.add(username)
		s.redirectMsg(w, r, "/login", "", "نام کاربری یا رمز عبور اشتباه است")
		return
	}
	s.limiter.reset(username)
	hours := s.St.SettingInt(r.Context(), "session_hours", 12)
	ss := store.Session{Token: auth.RandomToken(32), UserID: u.ID, CSRF: auth.RandomToken(32), ExpiresAt: store.Now().Add(time.Duration(hours) * time.Hour)}
	if err := s.St.CreateSession(r.Context(), ss); err != nil {
		s.fail(w, r, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: ss.Token, Path: "/", HttpOnly: true, Secure: s.CookieSecure,
		SameSite: http.SameSiteLaxMode, Expires: ss.ExpiresAt})
	s.St.Audit(r.Context(), nil, u.ID, "user.login", "user", u.Username, "")
	http.Redirect(w, r, "/today", http.StatusSeeOther)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if ss := sessionOf(r); ss != nil {
		_ = s.St.DeleteSession(r.Context(), ss.Token)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (s *Server) passwordPage(w http.ResponseWriter, r *http.Request) {
	s.render(w, "password", s.view(r, w, "تغییر رمز عبور", ""))
}

func (s *Server) passwordPost(w http.ResponseWriter, r *http.Request) {
	u := userOf(r)
	if !auth.CheckPassword(u.PasswordHash, r.FormValue("current")) {
		s.redirectMsg(w, r, "/me/password", "", "رمز فعلی اشتباه است")
		return
	}
	if r.FormValue("new") != r.FormValue("confirm") {
		s.redirectMsg(w, r, "/me/password", "", "تکرار رمز جدید یکسان نیست")
		return
	}
	h, err := auth.HashPassword(r.FormValue("new"))
	if err != nil {
		s.redirectMsg(w, r, "/me/password", "", err.Error())
		return
	}
	if err := s.St.SetPassword(r.Context(), u.ID, h); err != nil {
		s.fail(w, r, err)
		return
	}
	s.redirectMsg(w, r, "/login", "رمز عوض شد؛ دوباره وارد شوید", "")
}

// reasonNames maps comma-separated scenario codes to the names defined in code (unknown codes stay).
func (s *Server) reasonNames(codes string) string {
	var out []string
	for _, c := range strings.Split(codes, ",") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if d := s.E.Defs.Get(c); d != nil {
			c = d.Name
		}
		out = append(out, c)
	}
	return strings.Join(out, "، ")
}
