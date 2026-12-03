package engine

import (
	"os"
	"testing"

	"htcrm/internal/sources"
	"htcrm/internal/store"
)

func TestDefaultContactSQLMatchesDocs(t *testing.T) {
	b, err := os.ReadFile("../../docs/queries/contacts.sql")
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != DefaultContactSQL {
		t.Fatal("docs/queries/contacts.sql and DefaultContactSQL differ; keep them identical")
	}
}

func TestParseProfiles(t *testing.T) {
	cols := []string{"seller_id", "business_name", "first_name", "last_name", "register_phone", "old_register_phone",
		"contact_id", "contact_role", "contact_title", "contact_first_name", "contact_last_name",
		"mobile_phone", "phone", "internal_phone", "contact_active", "is_restricted_number", "is_default_contact"}
	res := &sources.Result{Columns: cols, Rows: [][]string{
		// seller 1: two contacts; the default one is second in the rows but must come right after the register number.
		{"1", "فروشگاه یک", "علی", "رضایی", "09120000001", "09120000009", "11", "sale_manager", "", "سارا", "کریمی", "09350000011", "02100000011", "", "1", "0", "0"},
		{"1", "فروشگاه یک", "علی", "رضایی", "09120000001", "09120000009", "12", "account_owner", "مدیر", "علی", "رضایی", "09120000001", "", "105", "1", "0", "1"},
		// the same contact row again (duplicate join row): numbers must not repeat
		{"1", "فروشگاه یک", "علی", "رضایی", "09120000001", "09120000009", "12", "account_owner", "مدیر", "علی", "رضایی", "09120000001", "", "105", "1", "0", "1"},
		// seller 2: no register phone, only an inactive and a restricted contact
		{"2", "دو", "", "", "", "", "21", "other", "", "", "", "09350000021", "", "", "0", "0", "0"},
		{"2", "دو", "", "", "", "", "22", "other", "", "", "", "09350000022", "", "", "1", "1", "0"},
		// seller 3: found, no contacts at all
		{"3", "سه", "", "", "0", "", "", "", "", "", "", "", "", "", "", "", ""},
	}}
	got, err := ParseProfiles(res)
	if err != nil {
		t.Fatal(err)
	}
	p1 := got[1]
	if !p1.Found || p1.Name != "فروشگاه یک" || p1.OwnerName != "علی رضایی" {
		t.Fatalf("seller 1 profile: %+v", p1)
	}
	var order []string
	for _, ph := range p1.Phones {
		order = append(order, ph.Kind+":"+ph.Number)
	}
	want := []string{"register:09120000001", "mobile:09120000001", "internal:105", "mobile:09350000011", "phone:02100000011", "old_register:09120000009"}
	if len(order) != len(want) {
		t.Fatalf("seller 1 phones %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("seller 1 phones %v, want %v", order, want)
		}
	}
	if !p1.Phones[1].IsDefault || p1.Phones[1].ContactName != "علی رضایی — مدیر" || p1.Primary() != "09120000001" {
		t.Fatalf("seller 1 default contact: %+v primary=%s", p1.Phones[1], p1.Primary())
	}
	// Seller 2 has no callable number: the primary falls back to the first stored one.
	p2 := got[2]
	if len(p2.Phones) != 2 || p2.Phones[0].Callable() || p2.Phones[1].Callable() || p2.Primary() != "09350000021" {
		t.Fatalf("seller 2: %+v primary=%s", p2.Phones, p2.Primary())
	}
	if p3 := got[3]; !p3.Found || len(p3.Phones) != 0 || p3.Primary() != "" {
		t.Fatalf("seller 3: %+v", p3)
	}
	if _, err := ParseProfiles(&sources.Result{Columns: []string{"id"}}); err == nil {
		t.Fatal("missing seller_id must be refused")
	}
	_ = store.PhoneRegister
}
