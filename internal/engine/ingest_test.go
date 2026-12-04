package engine

import (
	"strings"
	"testing"

	"htcrm/internal/sources"
)

func TestGroupBySeller(t *testing.T) {
	res := &sources.Result{
		Columns: []string{"seller_id", "campaign_id", "Seller_Name", "phone", "hours_stopped"},
		Rows: [][]string{
			{"20", "c1", "Beta", "0912", "80"},
			{"10", "c2", "Alpha", "", "75"},
			{"10", "c3", "", "0935", "90"},
			{"", "x", "", "", ""},
			{"abc", "x", "", "", ""},
			{"30.0", "c9", "Gamma", "", "1"},
		},
	}
	got, st, err := GroupBySeller(res, true)
	if err != nil {
		t.Fatal(err)
	}
	if st.Skipped != 2 || len(got) != 3 || st.NoPhone != 1 {
		t.Fatalf("stats=%+v len=%d", st, len(got))
	}
	if got[0].SellerID != 10 || got[0].Name != "Alpha" || got[0].Phone != "0935" {
		t.Fatalf("seller 10 merged wrong: %+v", got[0])
	}
	ev := ParseEvidence(got[0].Evidence)
	if ev.TotalRows != 2 || len(ev.Columns) != 2 || ev.Columns[0] != "campaign_id" || ev.Rows[1][0] != "c3" {
		t.Fatalf("evidence wrong: %+v", ev)
	}
	if got[2].SellerID != 30 {
		t.Fatalf("float id not parsed: %+v", got[2])
	}
}

func TestGroupBySellerMissingColumn(t *testing.T) {
	if _, _, err := GroupBySeller(&sources.Result{Columns: []string{"id"}}, true); err == nil {
		t.Fatal("expected error")
	}
	if _, _, err := GroupBySeller(&sources.Result{Columns: []string{"seller_id"}, Rows: [][]string{{"1"}}}, true); err == nil {
		t.Fatal("expected error when phone column is missing")
	}
	if _, _, err := GroupBySeller(&sources.Result{Columns: []string{"seller_id", "phone"}, Rows: [][]string{{"x", ""}}}, true); err == nil {
		t.Fatal("expected error when no valid ids")
	}
}

func TestEvidenceCap(t *testing.T) {
	res := &sources.Result{Columns: []string{"seller_id", "phone", "v"}}
	for i := 0; i < MaxEvidenceRows+5; i++ {
		res.Rows = append(res.Rows, []string{"1", "0912", "x"})
	}
	got, _, _ := GroupBySeller(res, true)
	ev := ParseEvidence(got[0].Evidence)
	if len(ev.Rows) != MaxEvidenceRows || ev.TotalRows != MaxEvidenceRows+5 {
		t.Fatalf("cap wrong: rows=%d total=%d", len(ev.Rows), ev.TotalRows)
	}
}

func TestMergeEvidence(t *testing.T) {
	prev := Evidence{Columns: []string{"seller_id", "last_spend_day", "usable_search"}, Rows: [][]string{{"1", "2026-11-22", "5000000"}}, TotalRows: 1}
	res := &sources.Result{Columns: []string{"seller_id", "usable_search", "spend_since_detected"}, Rows: [][]string{{"1", "7000000", "0"}}}
	got := MergeEvidence(prev, res)
	if strings.Join(got.Columns, ",") != "seller_id,last_spend_day,usable_search,spend_since_detected" ||
		strings.Join(got.Rows[0], ",") != "1,2026-11-22,7000000,0" {
		t.Fatalf("merged = %+v", got)
	}
	if got := MergeEvidence(Evidence{}, res); len(got.Columns) != 3 {
		t.Fatalf("no previous evidence: %+v", got)
	}
}
