package web

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"htcrm/internal/engine"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// ---------- contact enrichment (admin) ----------

// contactForm is what the admin page edits; it is also used to test an unsaved configuration.
type contactForm struct {
	SourceID    int64
	SQL         string
	RefreshDays int
	TestIDs     string
}

func (s *Server) contactsPage(w http.ResponseWriter, r *http.Request) {
	set, err := s.St.Settings(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	f := contactForm{SQL: set[engine.SettingContactSQL], RefreshDays: 30}
	f.SourceID, _ = strconv.ParseInt(set[engine.SettingContactSource], 10, 64)
	if n, err := strconv.Atoi(set[engine.SettingContactRefresh]); err == nil {
		f.RefreshDays = n
	}
	if strings.TrimSpace(f.SQL) == "" {
		f.SQL = engine.DefaultContactSQL
	}
	v := s.view(r, w, "اطلاعات سلر", "admin/contacts")
	s.renderContacts(w, r, v, f)
}

func (s *Server) renderContacts(w http.ResponseWriter, r *http.Request, v *View, f contactForm) {
	srcs, err := s.St.Sources(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	cc, err := s.E.Contacts(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["F"] = f
	v.D["Sources"] = srcs
	v.D["Active"] = cc != nil
	v.D["Default"] = engine.DefaultContactSQL
	v.D["Batch"] = engine.ContactBatch
	s.render(w, "contacts", v)
}

var idListRe = regexp.MustCompile(`\d+`)

func (s *Server) contactsSave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	f := contactForm{
		SourceID:    int64(formInt(r, "source_id", 0)),
		SQL:         strings.TrimSpace(r.FormValue("sql")),
		RefreshDays: formInt(r, "refresh_days", -1),
		TestIDs:     r.FormValue("test_ids"),
	}
	v := s.view(r, w, "اطلاعات سلر", "admin/contacts")
	if r.FormValue("action") == "default" {
		f.SQL = engine.DefaultContactSQL
		v.Flash = "کوئری پیشنهادی در کادر گذاشته شد؛ هنوز ذخیره نشده است."
		s.renderContacts(w, r, v, f)
		return
	}
	if f.RefreshDays < 0 || f.RefreshDays > 365 {
		v.Err = "دورهٔ تازه‌سازی باید بین ۰ و ۳۶۵ روز باشد"
		s.renderContacts(w, r, v, f)
		return
	}
	if f.SourceID > 0 && !strings.Contains(f.SQL, ":seller_ids") {
		v.Err = "کوئری باید پارامتر :seller_ids را داشته باشد (مثلاً WHERE s.id IN (:seller_ids))"
		s.renderContacts(w, r, v, f)
		return
	}

	if r.FormValue("action") == "test" {
		var ids []int64
		seen := map[int64]bool{}
		for _, m := range idListRe.FindAllString(latinDigits(f.TestIDs), -1) {
			if id, err := strconv.ParseInt(m, 10, 64); err == nil && id > 0 && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		if f.SourceID <= 0 || len(ids) == 0 || len(ids) > 20 {
			v.Err = "برای تست، منبع داده و بین ۱ تا ۲۰ شناسهٔ سلر لازم است"
			s.renderContacts(w, r, v, f)
			return
		}
		src, err := s.St.Source(ctx, f.SourceID)
		if err != nil {
			v.Err = "منبع داده پیدا نشد"
			s.renderContacts(w, r, v, f)
			return
		}
		got, res, err := s.E.FetchProfiles(ctx, &engine.ContactConfig{Source: src, SQL: f.SQL, RefreshDays: f.RefreshDays}, ids, sources.PurposeTest)
		if err != nil {
			v.Err = err.Error()
			s.renderContacts(w, r, v, f)
			return
		}
		list := make([]store.SellerProfile, 0, len(got))
		for _, p := range got {
			list = append(list, p)
		}
		sort.Slice(list, func(i, j int) bool { return list[i].SellerID < list[j].SellerID })
		v.D["TestProfiles"] = list
		if res != nil {
			v.D["TestRows"] = len(res.Rows)
			v.D["TestMs"] = res.Duration.Milliseconds()
		}
		v.Flash = "تست اجرا شد؛ چیزی ذخیره نشد."
		s.renderContacts(w, r, v, f)
		return
	}

	src := ""
	if f.SourceID > 0 {
		src = strconv.FormatInt(f.SourceID, 10)
	}
	for k, val := range map[string]string{
		engine.SettingContactSource:  src,
		engine.SettingContactSQL:     f.SQL,
		engine.SettingContactRefresh: strconv.Itoa(f.RefreshDays),
	} {
		if err := s.St.SetSetting(ctx, k, val); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	s.St.Audit(ctx, nil, userOf(r).ID, "contacts.save", "settings", engine.SettingContactSource, src)
	msg := "ذخیره شد. از اجرای بعدی سناریوها، اطلاعات تماس سلرها از این منبع گرفته می‌شود."
	if src == "" {
		msg = "ذخیره شد. گرفتن اطلاعات تماس خاموش است؛ کوئری هر سناریو باید خودش ستون phone داشته باشد."
	}
	s.redirectMsg(w, r, "/admin/contacts", msg, "")
}

// sellerRefresh fetches one seller's profile now (seller and case pages).
func (s *Server) sellerRefresh(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	back := "/sellers/" + strconv.FormatInt(id, 10)
	if c := r.FormValue("case"); c != "" {
		if cid, err := strconv.ParseInt(c, 10, 64); err == nil && cid > 0 {
			back = "/cases/" + strconv.FormatInt(cid, 10)
		}
	}
	p, err := s.E.RefreshProfile(r.Context(), id)
	if err != nil {
		s.redirectMsg(w, r, back, "", err.Error())
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "seller.refresh", "seller", strconv.FormatInt(id, 10), "")
	if !p.Found {
		s.redirectMsg(w, r, back, "", "این سلر در دیتابیس سلرها پیدا نشد")
		return
	}
	s.redirectMsg(w, r, back, "اطلاعات تماس سلر از دیتابیس سلرها تازه شد", "")
}

// sellersRecover fills missing contact profiles across the seller list, independent of search and paging.
func (s *Server) sellersRecover(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(latinDigits(r.PostFormValue("q")))
	page, _ := strconv.Atoi(r.PostFormValue("page"))
	back := sellersURL(q, max(page, 1))
	result, err := s.E.RecoverMissingProfiles(r.Context())
	if result.Checked > 0 {
		detail := fmt.Sprintf("checked=%d recovered=%d unavailable=%d completed=%t",
			result.Checked, result.Recovered, result.Unavailable, err == nil)
		s.St.Audit(r.Context(), nil, userOf(r).ID, "seller.recover_missing", "seller", "", detail)
	}
	switch {
	case errors.Is(err, engine.ErrRecoverySourceUnavailable):
		s.redirectMsg(w, r, back, "", engine.ErrRecoverySourceUnavailable.Error())
	case errors.Is(err, engine.ErrRecoveryInProgress):
		s.redirectMsg(w, r, back, "", engine.ErrRecoveryInProgress.Error())
	case errors.Is(err, engine.ErrRecoveryTooSoon):
		s.redirectMsg(w, r, back, "", fa(err.Error()))
	case err != nil:
		s.Log.Error("seller profile recovery failed", "error_type", fmt.Sprintf("%T", err), "checked", result.Checked)
		msg := "بازیابی کامل نشد. وضعیت منبع اطلاعات سلر را بررسی کنید و دوباره تلاش کنید."
		if result.Recovered > 0 {
			msg += fmt.Sprintf(" اطلاعات %s سلر تا زمان توقف ذخیره شد.", fa(result.Recovered))
		}
		s.redirectMsg(w, r, back, "", msg)
	case result.Checked == 0:
		s.redirectMsg(w, r, back, "سلری با پروفایل کاملاً خالی پیدا نشد.", "")
	default:
		msg := fmt.Sprintf("%s سلر بررسی شد. داده‌های %s سلر بازیابی شد.", fa(result.Checked), fa(result.Recovered))
		if result.Unavailable > 0 {
			msg += fmt.Sprintf(" برای %s سلر داده‌ای در منبع پیدا نشد.", fa(result.Unavailable))
		}
		if skipped := result.Checked - result.Recovered - result.Unavailable; skipped > 0 {
			msg += fmt.Sprintf(" پروفایل %s سلر دیگر هنگام بازیابی به‌روز شده بود.", fa(skipped))
		}
		s.redirectMsg(w, r, back, msg, "")
	}
}

// contactRoles are the Persian labels of marketplace_seller_contacts.role (live metadata, 2026-12-03).
var contactRoles = map[string]string{
	"admin_general":       "مدیر کل پنل",
	"admin_promotions":    "مدیر پروموشن",
	"sale_manager":        "مدیر فروش",
	"admin_content":       "مدیر محتوا",
	"category_manager":    "مدیر دسته‌بندی",
	"admin_finance":       "مدیر مالی",
	"account_owner":       "صاحب حساب",
	"business_partner":    "شریک تجاری",
	"digiexpress_manager": "مدیر دیجی‌اکسپرس",
	"other":               "سایر",
}
