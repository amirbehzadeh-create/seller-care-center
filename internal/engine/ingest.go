package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"htcrm/internal/sources"
)

// Reserved result columns of a candidate query. Everything else becomes evidence.
//
//	seller_id (required), seller_name|name, phone|mobile, segment
var (
	colSeller  = []string{"seller_id"}
	colName    = []string{"seller_name", "name"}
	colPhone   = []string{"phone", "mobile", "phone_number"}
	colSegment = []string{"segment"}
)

// MaxEvidenceRows limits evidence rows kept per seller and signal.
const MaxEvidenceRows = 30

// SellerBatch is all result rows of one seller.
type SellerBatch struct {
	SellerID int64
	Name     string
	Phone    string
	Segment  string
	Evidence string // JSON
}

// Evidence is the JSON stored on a signal.
type Evidence struct {
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
	TotalRows int        `json:"total_rows"`
}

func findCol(cols []string, names []string) int {
	for i, c := range cols {
		lc := strings.ToLower(strings.TrimSpace(c))
		for _, n := range names {
			if lc == n {
				return i
			}
		}
	}
	return -1
}

// GroupStats summarises a grouping pass.
type GroupStats struct {
	Skipped int // rows without a valid seller_id
	NoPhone int // sellers whose rows had no phone value
}

// CheckColumns verifies the required columns of a candidate query result.
// phone is required only when no contact lookup is configured (requirePhone); with one, the panel
// fills every number from the seller database before any call is created.
func CheckColumns(cols []string, requirePhone bool) error {
	if findCol(cols, colSeller) < 0 {
		return errors.New("خروجی کوئری ستون seller_id ندارد")
	}
	if requirePhone && findCol(cols, colPhone) < 0 {
		return errors.New("خروجی کوئری ستون phone ندارد؛ کوئری باید شمارهٔ تماس سلر را برگرداند")
	}
	return nil
}

// GroupBySeller turns query rows into one batch per seller (sorted by seller id).
// seller_id is required, phone too unless requirePhone is false. Rows with an empty or non-numeric seller_id are skipped.
func GroupBySeller(res *sources.Result, requirePhone bool) ([]SellerBatch, GroupStats, error) {
	var st GroupStats
	if err := CheckColumns(res.Columns, requirePhone); err != nil {
		return nil, st, err
	}
	si := findCol(res.Columns, colSeller)
	ni, pi, gi := findCol(res.Columns, colName), findCol(res.Columns, colPhone), findCol(res.Columns, colSegment)

	var evCols []string
	var evIdx []int
	for i, c := range res.Columns {
		if i == si || i == ni || i == pi || i == gi {
			continue
		}
		evCols = append(evCols, c)
		evIdx = append(evIdx, i)
	}

	type acc struct {
		b  SellerBatch
		ev Evidence
	}
	m := map[int64]*acc{}
	for _, row := range res.Rows {
		raw := strings.TrimSpace(row[si])
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			// Values like "123.0" from some engines.
			if f, ferr := strconv.ParseFloat(raw, 64); ferr == nil && f > 0 && f == float64(int64(f)) {
				id = int64(f)
			} else {
				st.Skipped++
				continue
			}
		}
		a, ok := m[id]
		if !ok {
			a = &acc{b: SellerBatch{SellerID: id}, ev: Evidence{Columns: evCols}}
			m[id] = a
		}
		if ni >= 0 && a.b.Name == "" {
			a.b.Name = strings.TrimSpace(row[ni])
		}
		if pi >= 0 && a.b.Phone == "" {
			a.b.Phone = strings.TrimSpace(row[pi])
		}
		if gi >= 0 && a.b.Segment == "" {
			a.b.Segment = strings.TrimSpace(row[gi])
		}
		a.ev.TotalRows++
		if len(a.ev.Rows) < MaxEvidenceRows {
			vals := make([]string, len(evIdx))
			for k, i := range evIdx {
				vals[k] = row[i]
			}
			a.ev.Rows = append(a.ev.Rows, vals)
		}
	}
	ids := make([]int64, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]SellerBatch, 0, len(ids))
	for _, id := range ids {
		a := m[id]
		b, err := json.Marshal(a.ev)
		if err != nil {
			return nil, st, err
		}
		a.b.Evidence = string(b)
		if a.b.Phone == "" {
			st.NoPhone++
		}
		out = append(out, a.b)
	}
	if len(res.Rows) > 0 && len(out) == 0 {
		return nil, st, fmt.Errorf("هیچ seller_id معتبری در %d ردیف خروجی پیدا نشد", len(res.Rows))
	}
	return out, st, nil
}

// ParseEvidence decodes stored evidence JSON (empty on error).
func ParseEvidence(s string) Evidence {
	var e Evidence
	_ = json.Unmarshal([]byte(s), &e)
	return e
}

// MergeEvidence lays a recheck result over a reason's stored evidence: the first stored row keeps
// its columns (the numbers the seller was listed with), columns the recheck also returns take the
// fresh value, and new recheck columns are appended. Without stored rows it is the recheck result.
func MergeEvidence(prev Evidence, res *sources.Result) Evidence {
	if len(prev.Rows) == 0 || len(res.Rows) == 0 {
		return Evidence{Columns: res.Columns, Rows: capRows(res.Rows), TotalRows: len(res.Rows)}
	}
	cols := append([]string(nil), prev.Columns...)
	row := append([]string(nil), prev.Rows[0]...)
	for len(row) < len(cols) {
		row = append(row, "")
	}
	idx := map[string]int{}
	for i, c := range cols {
		idx[strings.ToLower(c)] = i
	}
	for j, c := range res.Columns {
		if i, ok := idx[strings.ToLower(c)]; ok {
			row[i] = res.Rows[0][j]
			continue
		}
		idx[strings.ToLower(c)] = len(cols)
		cols = append(cols, c)
		row = append(row, res.Rows[0][j])
	}
	return Evidence{Columns: cols, Rows: [][]string{row}, TotalRows: 1}
}
