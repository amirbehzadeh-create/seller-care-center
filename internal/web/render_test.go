package web

import (
	"bytes"
	"database/sql"
	"io"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"htcrm/internal/engine"
	"htcrm/internal/scenarios"
	"htcrm/internal/store"
)

// Renders every page with representative data so template field errors fail in tests, not in production.
func TestRenderAllPages(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &engine.Engine{TZ: tz, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := New(e, e.Log, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	u := &store.User{ID: 1, Username: "admin", DisplayName: "ادمین", Role: store.RoleAdmin, Active: true}
	seller := &store.Seller{ID: 1001, Name: "فروشگاه", Phone: "09120000000", Segment: "HS"}
	sig := store.Signal{ID: 1, SellerID: 1001, ScenarioID: 1, ScenarioCode: "CALL-03", ScenarioName: "توقف", Priority: 3,
		FirstSeenAt: now, LastSeenAt: now, Evidence: `{"columns":["a"],"rows":[["1"]],"total_rows":3}`, Status: "open",
		CaseID: sql.NullInt64{Int64: 5, Valid: true}, LastReviewAt: sql.NullTime{Time: now, Valid: true}}
	calls := []store.Call{{ID: 1, Result: "failed", FailLabel: "پاسخ نداد", Tags: "charged,x", Notes: "a\nb", CalledAt: now, NextDate: day},
		{ID: 2, Result: "success", Notes: "ok", CalledAt: now}}
	cases := []store.Case{{ID: 5, Status: "open", CreatedAt: now}, {ID: 4, Status: "closed", Outcome: "success", ClosedAt: sql.NullTime{Time: now, Valid: true}}}
	seller.OwnerName, seller.ProfileStatus, seller.ProfileFetchedAt = "علی رضایی", "ok", sql.NullTime{Time: now, Valid: true}
	phones := []store.SellerPhone{{Kind: store.PhoneRegister, Number: "09120000000", Active: true, Role: "account"},
		{Kind: store.PhoneMobile, Number: "09350000000", ContactName: "سارا — مدیر", Role: "sale_manager", IsDefault: true, Active: true},
		{Kind: store.PhoneLandline, Number: "02100000000", Role: "other", Restricted: true, Active: true},
		{Kind: store.PhoneOldRegister, Number: "09120000009", Active: true, Role: "account"}}
	hist := map[string]any{"Seller": seller, "Phones": phones, "ContactsOn": true, "History": []store.Signal{sig}, "Calls": calls, "Cases": cases,
		"TagLabels": map[string]string{"charged": "شارژ"}, "Cooldown": "تماس موفق ..."}
	merge := func(extra map[string]any) map[string]any {
		m := map[string]any{}
		for k, v := range hist {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}
	task := &store.Task{ID: 9, CaseID: 5, AttemptNo: 2, PlannedDate: day, Pinned: true, Overdue: true}
	run := store.Run{ID: 3, ScenarioCode: "CALL-03", Status: "failed", Error: sql.NullString{String: "x", Valid: true}, StartedAt: now, TriggerKind: "manual"}
	sc := &store.Scenario{ID: 1, Code: "CALL-03", Name: "n", ScheduleKind: "daily", ScheduleTime: "10:00", ScheduleDay: 15,
		SourceID: sql.NullInt64{Int64: 1, Valid: true}, CandidateSQL: "SELECT :a", RecheckSQL: "SELECT :seller_id", Version: 2}
	src := store.DataSource{ID: 1, Name: "demo", Kind: "mysql", DSNEnv: "HT_SRC_DEMO", Active: true, LastRunAt: sql.NullTime{Time: now, Valid: true}}

	pages := map[string]map[string]any{
		"login":    {},
		"password": {},
		"today": {"Day": day, "IsToday": true, "Capacity": 20, "Done": 3, "Prev": day, "Next": day,
			"Items": []store.QueueItem{{TaskID: 1, CaseID: 5, SellerID: 1001, SellerName: "x", Phone: "0912", Reasons: "CALL-03", Overdue: true, OverdueSince: day, Pinned: true, ClaimedBy: "y"}}},
		"case": merge(map[string]any{"Case": &store.Case{ID: 5, SellerID: 1001, Status: "open"}, "ClaimedBy": "علی",
			"Reasons": []openReason{{Signal: sig, Evidence: engine.ParseEvidence(sig.Evidence), Script: "سلام\nخوبید",
				Summary: []scenarios.Line{{Label: "خرج", Value: "۱۲۰ میلیون تومان", Strong: true}, {Label: "x", Value: "y"}}}},
			"Task": task, "FailReasons": []store.FailReason{{Code: "no_answer", Label: "پاسخ نداد", RetryDays: 1, CountsAttempt: true}},
			"Tags": []store.OutcomeTag{{Code: "charged", Label: "شارژ"}}, "Days": []dayOption{{Day: day, Label: "شنبه", Room: 0}, {Day: day, Label: "یک", Room: 3}},
			"MaxAttempts": 3, "Form": callForm{Step: "auto"}}),
		"seller": merge(nil),
		"sellers": {"Q": "x", "Total": 2, "Page": 2, "PrevURL": "/sellers?page=1", "NextURL": "/sellers?page=3",
			"List": []store.SellerRow{{Seller: *seller, CreatedAt: now, Signals: 2, Calls: 1, CaseStatus: "open", CaseID: sql.NullInt64{Int64: 1, Valid: true}},
				{Seller: *seller, CaseStatus: "closed", CaseOutcome: store.OutSuccess}, {Seller: *seller}}},
		"plan": {"Days": []planDay{{Day: day, Capacity: 20, Planned: 5, Pinned: 1, Done: 2, Override: true, Note: "n"}},
			"Template": [7]store.CapacityDay{{Working: true, Capacity: 20}}, "WeekdayNames": []string{"ش", "ی", "د", "س", "چ", "پ", "ج"},
			"Overrides": []store.CapacityOverride{{Day: day, Capacity: 0, Note: "تعطیل"}},
			"Backlog":   []store.QueueItem{{CaseID: 1, SellerID: 2, Reasons: "A"}}, "Stats": store.TodayStats{OpenCases: 3}, "Horizon": 10},
		"dashboard": {"From": day, "To": day, "Stats": store.TodayStats{}, "Funnels": []store.ScenarioFunnel{{Code: "A", Calls: 3, Success: 1}},
			"Fails": []store.LabelCount{{Label: "a", Count: 1}}, "Outcomes": []store.LabelCount{}, "Agents": []store.AgentStat{{Name: "a", Calls: 2, Success: 1}},
			"Daily": []store.DayStat{{Day: day, Success: 2, Failed: 1}}, "MaxDay": 3, "Tags": []store.LabelCount{}, "Suppressed": []store.Signal{sig}},
		"scenarios": {"Scenarios": []store.Scenario{*sc}, "LastRun": map[int64]store.Run{1: run}, "StepCount": map[string]int{"CALL-03": 3}},
		"scenario": {"S": sc, "Def": scenarios.Call10(), "Params": []paramView{{Key: "a", Label: "آ", Unit: "ریال", Value: "1"}},
			"Steps":   []stepView{{N: 1, Name: "a", Role: "r", Source: "demo", SQL: "SELECT 1"}, {N: 2, Name: "b", Role: "r", SourceMissing: true, MissingKeep: true, SQL: "SELECT 2"}},
			"Recheck": stepView{Name: "c", Role: "r", Source: "demo", SQL: "SELECT 3"}, "TestSteps": "مرحلهٔ ۱: ۲ سلر",
			"TestKind": "test", "TestCols": []string{"seller_id"}, "TestRows": [][]string{{"1"}}, "TestTotal": 1, "TestMs": int64(5), "TestTruncated": true,
			"Runs": []store.Run{run}, "Revisions": []store.Revision{{Version: 1, Snapshot: "{}", ChangedAt: now}}},
		"runs":     {"Runs": []store.Run{run}},
		"sources":  {"Sources": []store.DataSource{src}, "Edit": &src, "Roles": []roleView{{Key: "demo", Label: "d", Used: "DEMO-08", SourceID: 1}, {Key: "x", Label: "x"}}},
		"lists":    {"FailReasons": []store.FailReason{{Code: "a", Label: "b"}}, "Tags": []store.OutcomeTag{{Code: "c", Label: "d"}}},
		"settings": {"Defs": settingDefs, "Values": map[string]string{"max_attempts": "3"}},
		"users":    {"Users": []store.User{*u}},
		"intake": {"NewKey": "sci_x", "NewKeyName": "لپ‌تاپ",
			"Statuses": []engine.IntakeStatus{{ScenarioID: 1, Code: "CALL-10", Name: "n", ScheduleTime: "10:00", Late: true, LastAt: &now, LastStatus: "failed", LastError: "x", LastSellers: 3},
				{ScenarioID: 2, Code: "CALL-08", Name: "m", ScheduleTime: "10:00", DueToday: true, Overdue: true, Late: true, DueDay: now},
				{ScenarioID: 2, Code: "CALL-03", Name: "m", ScheduleTime: "10:00", ArrivedToday: true}},
			"Tokens": []store.IntakeToken{{ID: 1, Name: "a", CreatedBy: "b", CreatedAt: now, LastUsedAt: sql.NullTime{Time: now, Valid: true}},
				{ID: 2, Name: "c", CreatedAt: now, RevokedAt: sql.NullTime{Time: now, Valid: true}}}},
		"contacts": {"F": contactForm{SourceID: 1, SQL: "SELECT 1", RefreshDays: 30, TestIDs: "1"}, "Sources": []store.DataSource{src}, "Active": true,
			"Default": "x", "Batch": 200, "TestRows": 3, "TestMs": int64(4),
			"TestProfiles": []store.SellerProfile{{SellerID: 1, Found: true, Name: "n", OwnerName: "o", Phones: phones}, {SellerID: 2}}},
	}
	if len(pages) != len(s.pages) {
		t.Fatalf("test covers %d pages, server has %d", len(pages), len(s.pages))
	}
	for name, d := range pages {
		v := &View{Title: name, Nav: "admin/scenarios", User: u, CSRF: "tok", Today: day, D: d, Flash: "ok", Err: "err"}
		var buf bytes.Buffer
		if err := s.pages[name].ExecuteTemplate(&buf, "layout", v); err != nil {
			t.Errorf("page %s: %v", name, err)
			continue
		}
		if !strings.Contains(buf.String(), "</html>") {
			t.Errorf("page %s rendered incompletely", name)
		}
	}
}

// A refused call submit renders the case page again; everything the agent entered must still be there.
func TestCaseFormKeepsEnteredValues(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &engine.Engine{TZ: tz, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := New(e, e.Log, false)
	if err != nil {
		t.Fatal(err)
	}
	day := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	req := httptest.NewRequest("POST", "/cases/5/call", strings.NewReader(url.Values{
		"result": {"failed"}, "fail_reason": {"no_answer"}, "step": {"pick_date"}, "pick_date": {"2026-12-05"},
		"tags": {"charged"}, "notes": {"سلر گفت هفتهٔ بعد شارژ می‌کند <b>"},
	}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := req.ParseForm(); err != nil {
		t.Fatal(err)
	}
	d := map[string]any{"Case": &store.Case{ID: 5, SellerID: 1001, Status: "open"}, "Seller": &store.Seller{ID: 1001},
		"History": []store.Signal{}, "Calls": []store.Call{}, "Cases": []store.Case{},
		"Task":        &store.Task{ID: 9, CaseID: 5, AttemptNo: 1, PlannedDate: day},
		"FailReasons": []store.FailReason{{Code: "busy", Label: "مشغول"}, {Code: "no_answer", Label: "پاسخ نداد"}},
		"Tags":        []store.OutcomeTag{{Code: "charged", Label: "شارژ"}, {Code: "other", Label: "سایر"}},
		"Days":        []dayOption{{Day: day.AddDate(0, 0, -1), Label: "جمعه", Room: 2}, {Day: day, Label: "شنبه", Room: 3}},
		"MaxAttempts": 3, "Form": callFormFrom(req)}
	v := &View{Title: "case", User: &store.User{ID: 1, Role: "agent"}, CSRF: "tok", Today: day, D: d, Err: "refused"}
	var buf bytes.Buffer
	if err := s.pages["case"].ExecuteTemplate(&buf, "layout", v); err != nil {
		t.Fatal(err)
	}
	html := buf.String()
	for _, want := range []string{
		`value="failed" checked`,
		`value="no_answer" selected`,
		`value="pick_date" selected`,
		`value="2026-12-05"  selected`,
		`value="charged" checked`,
		`سلر گفت هفتهٔ بعد شارژ می‌کند &lt;b&gt;</textarea>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{`value="success" required checked`, `value="busy" selected`, `value="other" checked`, `value="auto" selected`} {
		if strings.Contains(html, bad) {
			t.Errorf("unexpected %q", bad)
		}
	}
}

func TestParseDay(t *testing.T) {
	d, err := parseDay("۱۴۰۵/۰۹/۱۵")
	if err != nil || d.Format("2006-01-02") != "2026-12-06" {
		t.Fatalf("got %v %v", d, err)
	}
	d, err = parseDay("2026-12-06")
	if err != nil || d.Format("2006-01-02") != "2026-12-06" {
		t.Fatalf("got %v %v", d, err)
	}
	for _, bad := range []string{"", "1405/13/01", "1405/07/31", "2026-02-30", "abc"} {
		if _, err := parseDay(bad); err == nil {
			t.Errorf("expected error for %q", bad)
		}
	}
}

// Agents never see the admin area; supervisors see only plan and runs in it; admins see all of it.
func TestHeaderAdminAreaByRole(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &engine.Engine{TZ: tz, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := New(e, e.Log, false)
	if err != nil {
		t.Fatal(err)
	}
	d := map[string]any{"Q": ""}
	for _, tc := range []struct {
		role, nav   string
		want, avoid []string
	}{
		{store.RoleAgent, "sellers", nil, []string{"admin-btn", `href="/plan"`, `href="/admin/`, `href="/dashboard"`}},
		{store.RoleSupervisor, "admin/plan", []string{`class="admin-btn on" href="/plan"`, `href="/plan" class="on"`, `href="/admin/runs"`},
			[]string{`href="/admin/scenarios"`, `href="/admin/users"`}},
		{store.RoleAdmin, "sellers", []string{`class="admin-btn" href="/admin/scenarios"`}, []string{`class="sub"`}},
		{store.RoleAdmin, "admin/users", []string{`href="/admin/users" class="on"`, `href="/plan"`, `href="/admin/sources"`}, nil},
	} {
		v := &View{Title: "t", Nav: tc.nav, User: &store.User{ID: 1, Role: tc.role, DisplayName: "x"}, CSRF: "tok", D: d}
		var buf bytes.Buffer
		if err := s.pages["sellers"].ExecuteTemplate(&buf, "layout", v); err != nil {
			t.Fatal(err)
		}
		html := buf.String()
		for _, w := range tc.want {
			if !strings.Contains(html, w) {
				t.Errorf("%s on %s: missing %s", tc.role, tc.nav, w)
			}
		}
		for _, a := range tc.avoid {
			if strings.Contains(html, a) {
				t.Errorf("%s on %s: must not contain %s", tc.role, tc.nav, a)
			}
		}
	}
}

func TestSellersRecoveryButtonReflectsSourceAvailability(t *testing.T) {
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := &engine.Engine{TZ: tz, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	s, err := New(e, e.Log, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, available := range []bool{true, false} {
		v := &View{
			User: &store.User{Role: store.RoleAgent},
			CSRF: "profile-recovery-test",
			D:    map[string]any{"RecoveryAvailable": available, "RecoveryReturnPage": 1},
		}
		var out bytes.Buffer
		if err := s.pages["sellers"].ExecuteTemplate(&out, "layout", v); err != nil {
			t.Fatal(err)
		}
		html := out.String()
		if !strings.Contains(html, "بازیابی داده‌های سلرها") || !strings.Contains(html, `action="/sellers/recover"`) || !strings.Contains(html, `value="profile-recovery-test"`) {
			t.Fatal("missing recovery action")
		}
		if unavailable := strings.Contains(html, "منبع اطلاعات سلر برای بازیابی فعال نیست"); unavailable == available {
			t.Fatalf("source available = %v, unavailable message = %v", available, unavailable)
		}
	}
}
