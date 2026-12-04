package store

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// ---------- seller profiles (contact enrichment) ----------

// Phone kinds, in the order they are offered to the agent.
const (
	PhoneRegister    = "register"     // account registration mobile
	PhoneMobile      = "mobile"       // a contact person's mobile
	PhoneLandline    = "phone"        // a contact person's phone
	PhoneInternal    = "internal"     // a contact person's internal extension
	PhoneOldRegister = "old_register" // previous registration mobile (history)
)

// SellerPhone is one number of a seller, with where it came from.
type SellerPhone struct {
	Kind        string
	Number      string
	ContactID   sql.NullInt64
	ContactName string
	Role        string
	IsDefault   bool
	Active      bool
	Restricted  bool
	Sort        int
}

// Callable reports whether the number is a reasonable first choice for a call.
func (p SellerPhone) Callable() bool {
	return p.Active && !p.Restricted && p.Kind != PhoneOldRegister && p.Kind != PhoneInternal
}

// SellerProfile is what the contact query returned for one seller.
type SellerProfile struct {
	SellerID  int64
	Found     bool
	Name      string // business name
	OwnerName string
	Phones    []SellerPhone // already sorted, best first
}

// Primary is the number shown in lists: the first callable one, else the first one at all.
func (p SellerProfile) Primary() string {
	for _, ph := range p.Phones {
		if ph.Callable() {
			return ph.Number
		}
	}
	if len(p.Phones) > 0 {
		return p.Phones[0].Number
	}
	return ""
}

// SellersNeedingProfile returns the ids (of the given ones) whose profile is missing or older than refreshDays.
func (s *Store) SellersNeedingProfile(ctx context.Context, ids []int64, refreshDays int) ([]int64, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	fresh := map[int64]bool{}
	cutoff := Now().Add(-time.Duration(refreshDays) * 24 * time.Hour)
	for start := 0; start < len(ids); start += 1000 {
		chunk := ids[start:min(start+1000, len(ids))]
		args := make([]any, 0, len(chunk)+1)
		args = append(args, cutoff)
		for _, id := range chunk {
			args = append(args, id)
		}
		rows, err := s.DB.QueryContext(ctx, `SELECT seller_id FROM sellers WHERE profile_fetched_at >= ? AND seller_id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			fresh[id] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	var out []int64
	for _, id := range ids {
		if !fresh[id] {
			out = append(out, id)
		}
	}
	return out, nil
}

// SaveProfile stores a fetched profile on an existing sellers row and replaces its phone list.
// A profile that was not found is remembered too, so the seller database is not asked again until refresh.
func SaveProfile(ctx context.Context, q querier, p SellerProfile) error {
	status := "ok"
	if !p.Found {
		status = "not_found"
	}
	if _, err := q.ExecContext(ctx, `UPDATE sellers SET
		  name       = IF(? <> '', ?, name),
		  owner_name = ?,
		  phone      = IF(? <> '', ?, phone),
		  profile_status = ?, profile_fetched_at = ?
		WHERE seller_id = ?`,
		p.Name, trunc(p.Name, 255), trunc(p.OwnerName, 255), p.Primary(), trunc(p.Primary(), 64), status, Now(), p.SellerID); err != nil {
		return err
	}
	if _, err := q.ExecContext(ctx, `DELETE FROM seller_phones WHERE seller_id = ?`, p.SellerID); err != nil {
		return err
	}
	for _, ph := range p.Phones {
		if _, err := q.ExecContext(ctx, `INSERT INTO seller_phones (seller_id, kind, number, contact_id, contact_name, role, is_default, active, restricted, sort)
			VALUES (?,?,?,?,?,?,?,?,?,?)`, p.SellerID, ph.Kind, trunc(ph.Number, 32), ph.ContactID, trunc(ph.ContactName, 255), trunc(ph.Role, 64),
			ph.IsDefault, ph.Active, ph.Restricted, ph.Sort); err != nil {
			return err
		}
	}
	return nil
}

// SellerPhones lists every stored number of a seller, best first.
func (s *Store) SellerPhones(ctx context.Context, sellerID int64) ([]SellerPhone, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, number, contact_id, contact_name, role, is_default, active, restricted, sort
		FROM seller_phones WHERE seller_id = ? ORDER BY sort, id`, sellerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SellerPhone
	for rows.Next() {
		var p SellerPhone
		if err := rows.Scan(&p.Kind, &p.Number, &p.ContactID, &p.ContactName, &p.Role, &p.IsDefault, &p.Active, &p.Restricted, &p.Sort); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MarkProfileStale makes the next run (or refresh) fetch this seller's profile again, e.g. after "wrong number".
func (s *Store) MarkProfileStale(ctx context.Context, sellerID int64) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE sellers SET profile_fetched_at = NULL WHERE seller_id = ?`, sellerID)
	return err
}

// CountWithoutPhone counts the given sellers that have no number at all.
func (s *Store) CountWithoutPhone(ctx context.Context, ids []int64) (int, error) {
	n := 0
	for start := 0; start < len(ids); start += 1000 {
		chunk := ids[start:min(start+1000, len(ids))]
		args := make([]any, len(chunk))
		for i, id := range chunk {
			args[i] = id
		}
		var c int
		if err := s.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM sellers WHERE phone = '' AND seller_id IN (`+
			strings.TrimSuffix(strings.Repeat("?,", len(chunk)), ",")+`)`, args...).Scan(&c); err != nil {
			return 0, err
		}
		n += c
	}
	return n, nil
}

// Only contact data counts here; a scenario's segment and evidence are independent of the seller profile.
const missingProfile = `s.name = '' AND s.owner_name = '' AND s.phone = ''
	AND NOT EXISTS (SELECT 1 FROM seller_phones p WHERE p.seller_id = s.seller_id)`

// MissingProfileIDs returns a page of sellers without any stored profile fields or phone records.
func (s *Store) MissingProfileIDs(ctx context.Context, afterID int64, limit int) ([]int64, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT s.seller_id FROM sellers s
		WHERE s.seller_id > ? AND `+missingProfile+` ORDER BY s.seller_id LIMIT ?`, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SaveMissingProfile rechecks the seller under a row lock before writing. Contact writers lock
// the seller row first, so a profile filled during the source query cannot be overwritten.
func SaveMissingProfile(ctx context.Context, tx *sql.Tx, p SellerProfile) (bool, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT s.seller_id FROM sellers s
		WHERE s.seller_id = ? AND `+missingProfile+` FOR UPDATE`, p.SellerID).Scan(&id)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, SaveProfile(ctx, tx, p)
}
