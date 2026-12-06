package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"htcrm/internal/engine"
	"htcrm/internal/store"
)

// Daily intake: the laptop collector (or an admin upload) sends each external scenario's result.

const (
	maxIntakeBody   = 64 << 20 // one snapshot (20,000 rows plus contacts) fits easily
	intakeGraceMins = 60       // input later than schedule time + this shows a warning
)

type ctxIntakeToken struct{}

// intakeAuth accepts only a valid, not revoked intake API key ("Authorization: Bearer ...").
func (s *Server) intakeAuth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		key = strings.TrimSpace(key)
		if !ok || !strings.HasPrefix(key, "sci_") || len(key) != 68 {
			jsonErr(w, http.StatusUnauthorized, "کلید API معتبر نیست")
			return
		}
		t, err := s.St.ActiveIntakeToken(r.Context(), engine.SHA256Hex(key))
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				s.Log.Error("intake token lookup", "err", err)
			}
			jsonErr(w, http.StatusUnauthorized, "کلید API معتبر نیست یا باطل شده است")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxIntakeToken{}, t)))
	})
}

func jsonOut(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func jsonErr(w http.ResponseWriter, status int, msg string) {
	jsonOut(w, status, map[string]string{"error": msg})
}

func (s *Server) apiIntakeConfig(w http.ResponseWriter, r *http.Request) {
	cfg, err := s.E.BuildIntakeConfig(r.Context())
	if err != nil {
		s.Log.Error("intake config", "err", err)
		jsonErr(w, http.StatusInternalServerError, "ساخت تنظیمات ناموفق بود")
		return
	}
	jsonOut(w, http.StatusOK, cfg)
}

type intakeResult struct {
	RunID     int64  `json:"run_id"`
	Status    string `json:"status"`
	Sellers   int    `json:"sellers"`
	NewCases  int    `json:"new_cases"`
	Resolved  int    `json:"resolved"`
	Error     string `json:"error,omitempty"`
	Scenario  string `json:"scenario"`
	ReceiptID string `json:"receipt"`
}

// importSnapshot checks the scenario and imports one snapshot. A second import on the same day
// replaces the first one's view of the day (signals missing from it are auto-resolved as usual).
func (s *Server) importSnapshot(ctx context.Context, code string, body io.Reader, userID int64, via string) (*intakeResult, int, error) {
	var snap engine.ScenarioSnapshot
	d := json.NewDecoder(body)
	d.DisallowUnknownFields()
	if err := d.Decode(&snap); err != nil {
		return nil, http.StatusBadRequest, fmt.Errorf("فایل ورودی خوانا نیست: %v", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return nil, http.StatusBadRequest, errors.New("فایل ورودی باید فقط یک نتیجه داشته باشد")
	}
	if code == "" {
		code = snap.Code
	}
	if !strings.EqualFold(snap.Code, code) {
		return nil, http.StatusBadRequest, errors.New("کد سناریوی آدرس با کد داخل فایل یکی نیست")
	}
	scs, err := s.St.Scenarios(ctx)
	if err != nil {
		return nil, http.StatusInternalServerError, err
	}
	var sc *store.Scenario
	for i := range scs {
		if strings.EqualFold(scs[i].Code, code) {
			sc = &scs[i]
		}
	}
	switch {
	case sc == nil:
		return nil, http.StatusNotFound, fmt.Errorf("سناریوی %s روی سرور نیست", code)
	case !sc.Active:
		return nil, http.StatusConflict, fmt.Errorf("سناریوی «%s» غیرفعال است", sc.Name)
	case sc.ScheduleKind != engine.ScheduleExternal:
		return nil, http.StatusConflict, fmt.Errorf("زمان‌بندی سناریوی «%s» روی «ورودی روزانه» نیست", sc.Name)
	}
	run, err := s.E.IngestSnapshot(ctx, sc.ID, snap, userID)
	res := &intakeResult{Scenario: sc.Code, ReceiptID: snap.Receipt}
	if run != nil {
		res.RunID, res.Status, res.Sellers, res.NewCases, res.Resolved = run.ID, run.Status, run.SellersCount, run.CasesNew, run.SignalsResolved
	}
	s.St.Audit(ctx, nil, userID, "intake", "scenario", sc.Code, fmt.Sprintf("%s؛ رسید %s؛ اجرا %d", via, snap.Receipt, res.RunID))
	if err != nil {
		res.Error = err.Error()
		return res, http.StatusUnprocessableEntity, err
	}
	return res, http.StatusOK, nil
}

func (s *Server) apiIntake(w http.ResponseWriter, r *http.Request) {
	t, _ := r.Context().Value(ctxIntakeToken{}).(*store.IntakeToken)
	via := "API"
	if t != nil {
		via = "API با کلید «" + t.Name + "»"
	}
	res, status, err := s.importSnapshot(r.Context(), r.PathValue("code"), http.MaxBytesReader(w, r.Body, maxIntakeBody), 0, via)
	if err != nil && res == nil {
		jsonErr(w, status, err.Error())
		return
	}
	jsonOut(w, status, res)
}

// ---------- admin page ----------

func (s *Server) intakePage(w http.ResponseWriter, r *http.Request) {
	v := s.view(r, w, "ورودی روزانه", "admin/intake")
	s.renderIntake(w, r, v)
}

func (s *Server) renderIntake(w http.ResponseWriter, r *http.Request, v *View) {
	toks, err := s.St.IntakeTokens(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	st, err := s.E.IntakeStatuses(r.Context(), intakeGraceMins)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v.D["Tokens"] = toks
	v.D["Statuses"] = st
	s.render(w, "intake", v)
}

func newIntakeKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "sci_" + hex.EncodeToString(b[:]), nil
}

func (s *Server) intakeTokenCreate(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" || len([]rune(name)) > 100 {
		s.redirectMsg(w, r, "/admin/intake", "", "برای کلید یک نام (تا ۱۰۰ حرف) بنویسید")
		return
	}
	key, err := newIntakeKey()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	u := userOf(r)
	id, err := s.St.CreateIntakeToken(r.Context(), name, engine.SHA256Hex(key), u.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, u.ID, "intake_token_create", "intake_token", fmt.Sprint(id), name)
	// Shown once, in this response only (never stored, never put in a cookie or URL).
	v := s.view(r, w, "ورودی روزانه", "admin/intake")
	v.D["NewKey"] = key
	v.D["NewKeyName"] = name
	w.Header().Set("Cache-Control", "no-store")
	s.renderIntake(w, r, v)
}

func (s *Server) intakeTokenRevoke(w http.ResponseWriter, r *http.Request) {
	id := pathID(r)
	if err := s.St.RevokeIntakeToken(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	s.St.Audit(r.Context(), nil, userOf(r).ID, "intake_token_revoke", "intake_token", fmt.Sprint(id), "")
	s.redirectMsg(w, r, "/admin/intake", "کلید باطل شد", "")
}

func (s *Server) intakeUpload(w http.ResponseWriter, r *http.Request) {
	f, hdr, err := r.FormFile("file")
	if err != nil {
		s.redirectMsg(w, r, "/admin/intake", "", "فایلی انتخاب نشده است")
		return
	}
	defer f.Close()
	if hdr.Size > maxIntakeBody {
		s.redirectMsg(w, r, "/admin/intake", "", "فایل بزرگ‌تر از حد مجاز است")
		return
	}
	res, _, err := s.importSnapshot(r.Context(), "", io.LimitReader(f, maxIntakeBody), userOf(r).ID, "بارگذاری دستی")
	if err != nil {
		s.redirectMsg(w, r, "/admin/intake", "", "ورودی ثبت نشد: "+err.Error())
		return
	}
	s.redirectMsg(w, r, "/admin/intake", fmt.Sprintf("ورودی %s ثبت شد: %d سلر، %d پروندهٔ تازه، %d دلیل برطرف‌شده", res.Scenario, res.Sellers, res.NewCases, res.Resolved), "")
}
