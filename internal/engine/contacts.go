package engine

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// ---------- contact enrichment ----------
//
// A scenario query only has to return seller_id (plus evidence). Right after it, the sellers it found
// whose profile is missing or older than contact_refresh_days are looked up with one fixed "contact
// query" on the seller database (another source), in batches. Business name, owner name and every
// phone number are stored; sellers.phone becomes the primary (first callable) number.
// Sellers whose profile is fresh are not looked up again.

// Settings keys.
const (
	SettingContactSource  = "contact_source_id"
	SettingContactSQL     = "contact_sql"
	SettingContactRefresh = "contact_refresh_days"
)

// ContactBatch is how many sellers go into one contact query.
const ContactBatch = 200

// DefaultContactSQL reads profiles from Marketplace MySQL (digikala_marketplace). One row per contact
// person; a seller without contacts still gets one row (contact columns NULL).
// Columns verified against live metadata on 2026-12-03 (receipt 52c002b2); never run on real data here.
// Kept identical to docs/queries/contacts.sql (a test checks that).
const DefaultContactSQL = `-- Seller Care Center: seller profile and every contact number (Marketplace MySQL, digikala_marketplace).
-- Input :seller_ids = the sellers a scenario run found (the panel fills it, up to 200 per query).
-- One row per contact person; a seller without contacts still returns one row with empty contact columns.
SELECT s.id                          AS seller_id,
       s.business_name_fa            AS business_name,
       s.first_name, s.last_name,
       s.register_phone, s.old_register_phone,
       c.id                          AS contact_id,
       c.role                        AS contact_role,
       c.title                       AS contact_title,
       c.first_name                  AS contact_first_name,
       c.last_name                   AS contact_last_name,
       c.mobile_phone, c.phone, c.internal_phone,
       c.active                      AS contact_active,
       c.is_restricted_number,
       (c.id = s.default_contact_id) AS is_default_contact
FROM marketplace_sellers s
LEFT JOIN marketplace_seller_contacts c ON c.marketplace_seller_id = s.id
WHERE s.id IN (:seller_ids)
ORDER BY s.id, c.id
`

// ContactConfig is the configured contact lookup, if any.
type ContactConfig struct {
	Source      *store.DataSource
	SQL         string
	RefreshDays int
}

// Contacts returns the contact lookup configuration, or nil when it is not set up.
func (e *Engine) Contacts(ctx context.Context) (*ContactConfig, error) {
	set, err := e.St.Settings(ctx)
	if err != nil {
		return nil, err
	}
	id, _ := strconv.ParseInt(strings.TrimSpace(set[SettingContactSource]), 10, 64)
	q := strings.TrimSpace(set[SettingContactSQL])
	if id <= 0 || q == "" {
		return nil, nil
	}
	src, err := e.St.Source(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	days, err := strconv.Atoi(strings.TrimSpace(set[SettingContactRefresh]))
	if err != nil || days < 0 {
		days = 30
	}
	return &ContactConfig{Source: src, SQL: q, RefreshDays: days}, nil
}

// FetchProfiles runs the contact query for ids (in batches) and returns one profile per requested id.
// Ids the query did not return come back with Found=false. Any error or truncated batch fails the
// whole fetch: a partial phone list must never look complete.
func (e *Engine) FetchProfiles(ctx context.Context, cc *ContactConfig, ids []int64, purpose string) (map[int64]store.SellerProfile, *sources.Result, error) {
	out := map[int64]store.SellerProfile{}
	var last *sources.Result
	for start := 0; start < len(ids); start += ContactBatch {
		batch := ids[start:min(start+ContactBatch, len(ids))]
		params, err := e.Params(&store.Scenario{}, time.Now())
		if err != nil {
			return nil, nil, err
		}
		params["seller_ids"] = batch
		res, err := e.Ex.Query(ctx, cc.Source, cc.SQL, params, purpose)
		if err != nil {
			return nil, nil, fmt.Errorf("کوئری اطلاعات تماس سلرها: %w", err)
		}
		if res.Truncated {
			return nil, nil, fmt.Errorf("خروجی کوئری اطلاعات تماس بیش از سقف %d ردیف منبع %s بود؛ سقف ردیف آن منبع را بالا ببرید", cc.Source.MaxRows, cc.Source.Name)
		}
		got, err := ParseProfiles(res)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range batch {
			p, ok := got[id]
			if !ok {
				p = store.SellerProfile{SellerID: id}
			}
			out[id] = p
		}
		last = res
	}
	return out, last, nil
}

var (
	colBusiness   = []string{"business_name", "seller_name", "name"}
	colFirst      = []string{"first_name"}
	colLast       = []string{"last_name"}
	colRegister   = []string{"register_phone"}
	colOldReg     = []string{"old_register_phone"}
	colContactID  = []string{"contact_id"}
	colRole       = []string{"contact_role", "role"}
	colTitle      = []string{"contact_title", "title"}
	colCFirst     = []string{"contact_first_name"}
	colCLast      = []string{"contact_last_name"}
	colMobile     = []string{"mobile_phone"}
	colLandline   = []string{"phone"}
	colInternal   = []string{"internal_phone"}
	colCActive    = []string{"contact_active", "active"}
	colRestricted = []string{"is_restricted_number", "restricted"}
	colDefault    = []string{"is_default_contact", "is_default"}
)

// ParseProfiles turns contact-query rows into profiles. Only seller_id is required; every other column
// is optional and recognised by name (see DefaultContactSQL). Duplicate numbers are kept once.
func ParseProfiles(res *sources.Result) (map[int64]store.SellerProfile, error) {
	si := findCol(res.Columns, colSeller)
	if si < 0 {
		return nil, errors.New("خروجی کوئری اطلاعات تماس ستون seller_id ندارد")
	}
	idx := func(names []string) int { return findCol(res.Columns, names) }
	bi, fi, li, ri, oi := idx(colBusiness), idx(colFirst), idx(colLast), idx(colRegister), idx(colOldReg)
	ci, rli, ti, cfi, cli := idx(colContactID), idx(colRole), idx(colTitle), idx(colCFirst), idx(colCLast)
	mi, pi, ii, ai, xi, di := idx(colMobile), idx(colLandline), idx(colInternal), idx(colCActive), idx(colRestricted), idx(colDefault)
	get := func(row []string, i int) string {
		if i < 0 {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	truthy := func(s string) bool { return s == "1" || strings.EqualFold(s, "true") }

	type acc struct {
		p    store.SellerProfile
		seen map[string]bool
	}
	m := map[int64]*acc{}
	add := func(a *acc, ph store.SellerPhone) {
		ph.Number = normalizePhone(ph.Number)
		if ph.Number == "" {
			return
		}
		key := ph.Kind + "|" + ph.Number + "|" + strconv.FormatInt(ph.ContactID.Int64, 10)
		if a.seen[key] {
			return
		}
		a.seen[key] = true
		a.p.Phones = append(a.p.Phones, ph)
	}
	for _, row := range res.Rows {
		id, err := strconv.ParseInt(get(row, si), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		a, ok := m[id]
		if !ok {
			a = &acc{p: store.SellerProfile{SellerID: id, Found: true}, seen: map[string]bool{}}
			a.p.Name = get(row, bi)
			a.p.OwnerName = strings.TrimSpace(get(row, fi) + " " + get(row, li))
			add(a, store.SellerPhone{Kind: store.PhoneRegister, Number: get(row, ri), Active: true, Role: "account", Sort: 0})
			add(a, store.SellerPhone{Kind: store.PhoneOldRegister, Number: get(row, oi), Active: true, Role: "account", Sort: 900})
			m[id] = a
		}
		cidRaw := get(row, ci)
		if cidRaw == "" {
			continue // seller without contacts
		}
		cid, _ := strconv.ParseInt(cidRaw, 10, 64)
		name := strings.TrimSpace(get(row, cfi) + " " + get(row, cli))
		if t := get(row, ti); t != "" {
			if name != "" {
				name += " — "
			}
			name += t
		}
		active := ai < 0 || truthy(get(row, ai))
		restricted := truthy(get(row, xi))
		isDefault := truthy(get(row, di))
		base := 100
		if isDefault {
			base = 10
		}
		if !active || restricted {
			base += 500
		}
		for _, k := range []struct {
			kind string
			i    int
			off  int
		}{{store.PhoneMobile, mi, 0}, {store.PhoneLandline, pi, 1}, {store.PhoneInternal, ii, 2}} {
			add(a, store.SellerPhone{Kind: k.kind, Number: get(row, k.i), ContactID: sql.NullInt64{Int64: cid, Valid: cid > 0},
				ContactName: name, Role: get(row, rli), IsDefault: isDefault, Active: active, Restricted: restricted, Sort: base + k.off})
		}
	}
	out := make(map[int64]store.SellerProfile, len(m))
	for id, a := range m {
		sort.SliceStable(a.p.Phones, func(i, j int) bool { return a.p.Phones[i].Sort < a.p.Phones[j].Sort })
		out[id] = a.p
	}
	return out, nil
}

// normalizePhone keeps digits and a leading +; empty or "0"-only values are dropped.
func normalizePhone(s string) string {
	var b strings.Builder
	for i, r := range strings.TrimSpace(s) {
		if (r >= '0' && r <= '9') || (r == '+' && i == 0) {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if strings.Trim(out, "0+") == "" {
		return ""
	}
	return out
}

// RefreshProfile fetches one seller's profile now and stores it (seller page button).
func (e *Engine) RefreshProfile(ctx context.Context, sellerID int64) (*store.SellerProfile, error) {
	cc, err := e.Contacts(ctx)
	if err != nil {
		return nil, err
	}
	if cc == nil {
		return nil, errors.New("کوئری اطلاعات تماس سلر هنوز در «ادمین ← اطلاعات سلر» تنظیم نشده است")
	}
	got, _, err := e.FetchProfiles(ctx, cc, []int64{sellerID}, sources.PurposeRecheck)
	if err != nil {
		return nil, err
	}
	p := got[sellerID]
	err = e.St.Tx(ctx, func(tx *sql.Tx) error {
		if err := store.UpsertSeller(ctx, tx, store.Seller{ID: sellerID}); err != nil {
			return err
		}
		return store.SaveProfile(ctx, tx, p)
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

var (
	ErrRecoverySourceUnavailable = errors.New("منبع اطلاعات سلر برای بازیابی فعال نیست")
	ErrRecoveryInProgress        = errors.New("بازیابی داده‌های سلرها در حال انجام است")
	ErrRecoveryTooSoon           = errors.New("بازیابی داده‌های سلرها همین چند دقیقه پیش انجام شد")
)

// RecoveryGap is the least time between two recoveries (any user): sellers just reported as not
// found are not queried again right away, and the seller database is not hit on every click.
const RecoveryGap = 5 * time.Minute

const settingLastRecovery = "last_profile_recovery_at"

type ProfileRecovery struct {
	Checked     int
	Recovered   int
	Unavailable int
}

// RecoverMissingProfiles fills only empty profiles. Each complete batch is committed independently
// so a source failure or cancellation can be retried without touching already recovered profiles.
func (e *Engine) RecoverMissingProfiles(ctx context.Context) (ProfileRecovery, error) {
	var result ProfileRecovery
	cc, err := e.Contacts(ctx)
	if err != nil {
		return result, err
	}
	if cc == nil || !cc.Source.Active {
		return result, ErrRecoverySourceUnavailable
	}
	release, err := e.St.Lock(ctx, "ht_profile_recovery", 0)
	if err != nil {
		return result, fmt.Errorf("%w: %w", ErrRecoveryInProgress, err)
	}
	defer release()
	set, err := e.St.Settings(ctx)
	if err != nil {
		return result, err
	}
	if last, err := time.Parse(time.RFC3339, set[settingLastRecovery]); err == nil {
		if wait := RecoveryGap - time.Since(last); wait > 0 {
			return result, fmt.Errorf("%w؛ %d دقیقهٔ دیگر دوباره امتحان کنید", ErrRecoveryTooSoon, int(wait.Minutes())+1)
		}
	}
	if err := e.St.SetSetting(ctx, settingLastRecovery, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return result, err
	}

	for afterID := int64(0); ; {
		ids, err := e.St.MissingProfileIDs(ctx, afterID, ContactBatch)
		if err != nil || len(ids) == 0 {
			return result, err
		}
		profiles, _, err := e.FetchProfiles(ctx, cc, ids, sources.PurposeContacts)
		if err != nil {
			return result, err
		}

		batch := ProfileRecovery{Checked: len(ids)}
		if err := e.St.Tx(ctx, func(tx *sql.Tx) error {
			for _, id := range ids {
				p := profiles[id]
				if !p.Found || (p.Name == "" && p.OwnerName == "" && len(p.Phones) == 0) {
					batch.Unavailable++
					continue
				}
				saved, err := store.SaveMissingProfile(ctx, tx, p)
				if err != nil {
					return err
				}
				if saved {
					batch.Recovered++
				}
			}
			return nil
		}); err != nil {
			return result, err
		}
		result.Checked += batch.Checked
		result.Recovered += batch.Recovered
		result.Unavailable += batch.Unavailable
		afterID = ids[len(ids)-1]
	}
}
