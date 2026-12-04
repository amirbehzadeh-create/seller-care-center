package engine

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"htcrm/internal/scenarios"
	"htcrm/internal/sources"
	"htcrm/internal/store"
)

// Scenario output without a phone column, enriched from fake marketplace_sellers/_contacts tables.
func TestIntegrationContactEnrichment(t *testing.T) {
	dsn := os.Getenv("HT_TEST_DSN")
	if dsn == "" {
		t.Skip("HT_TEST_DSN not set")
	}
	if !regexp.MustCompile(`/[^/?]*test[^/?]*(\?|$)`).MatchString(dsn) {
		t.Fatal("refusing to run: database name in HT_TEST_DSN must contain 'test'")
	}
	ctx := context.Background()
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.DB.Close()
	resetDB(t, st.DB)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st.DB, `CREATE TABLE it_cand (seller_id BIGINT, seller_name VARCHAR(64))`)
	mustExec(t, st.DB, `INSERT INTO it_cand VALUES (1,'one'),(2,'two'),(3,'three')`)
	mustExec(t, st.DB, `CREATE TABLE marketplace_sellers (id BIGINT PRIMARY KEY, business_name_fa VARCHAR(100), first_name VARCHAR(60), last_name VARCHAR(60),
		register_phone VARCHAR(12), old_register_phone VARCHAR(12), default_contact_id INT)`)
	mustExec(t, st.DB, `CREATE TABLE marketplace_seller_contacts (id INT PRIMARY KEY, marketplace_seller_id BIGINT, active TINYINT, first_name VARCHAR(60),
		last_name VARCHAR(60), role VARCHAR(32), title VARCHAR(60), mobile_phone VARCHAR(12), phone VARCHAR(12), internal_phone VARCHAR(12), is_restricted_number TINYINT)`)
	// Seller 1: register + default contact mobile + a restricted contact. Seller 2: register only. Seller 3: missing.
	mustExec(t, st.DB, `INSERT INTO marketplace_sellers VALUES (1,'Shop One','Ali','A','09120000001','09190000001',11),(2,'Shop Two','Sara','B','09120000002',NULL,NULL)`)
	mustExec(t, st.DB, `INSERT INTO marketplace_seller_contacts VALUES
		(11,1,1,'Reza','R','account_owner',NULL,'09350000001','02100000001',NULL,0),
		(12,1,1,'Nima','N','sale_manager',NULL,'09360000001',NULL,'101',1)`)

	os.Setenv("HT_SRC_IT", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))

	srcID, err := st.SaveSource(ctx, store.DataSource{Name: "it", Kind: "mysql", DSNEnv: "HT_SRC_IT", TimeoutSec: 20, MaxRows: 100, RecheckPerMinute: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	sc := store.Scenario{Code: "IT-C", Name: "C", Priority: 10, Active: true, SourceID: sql.NullInt64{Int64: srcID, Valid: true},
		ScheduleKind: "manual", ScheduleTime: "10:00", ScheduleDay: 15, ParamsJSON: `{}`,
		CandidateSQL: `SELECT seller_id, seller_name FROM it_cand`}
	e.Defs = scenarios.NewRegistry(itDef("IT-C", sc.CandidateSQL, ""))
	if err := e.SetRoleSource(ctx, "it", srcID); err != nil {
		t.Fatal(err)
	}
	scID, err := st.SaveScenario(ctx, sc, 0, "{}")
	if err != nil {
		t.Fatal(err)
	}

	// Without a contact source the phone column stays mandatory.
	if _, err := e.RunScenario(ctx, scID, "manual", 0); err == nil {
		t.Fatal("run without phone column and without contact source should fail")
	}

	if err := st.SetSetting(ctx, SettingContactSource, strconv.FormatInt(srcID, 10)); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, SettingContactSQL, DefaultContactSQL); err != nil {
		t.Fatal(err)
	}
	run, err := e.RunScenario(ctx, scID, "manual", 0)
	if err != nil {
		t.Fatalf("run with contacts: %v", err)
	}
	if run.SellersCount != 3 {
		t.Fatalf("sellers = %d, want 3", run.SellersCount)
	}

	s1, err := st.Seller(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if s1.Phone != "09120000001" || s1.Name != "Shop One" || s1.OwnerName != "Ali A" || s1.ProfileStatus != "ok" {
		t.Fatalf("seller 1 = %+v", s1)
	}
	ph, err := st.SellerPhones(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	nums := map[string]store.SellerPhone{}
	for _, p := range ph {
		nums[p.Number] = p
	}
	for _, n := range []string{"09120000001", "09190000001", "09350000001", "02100000001", "09360000001"} {
		if _, ok := nums[n]; !ok {
			t.Errorf("seller 1 missing number %s (have %v)", n, ph)
		}
	}
	if ph[0].Number != "09120000001" {
		t.Errorf("first number = %s, want register phone", ph[0].Number)
	}
	if p := nums["09360000001"]; p.Callable() {
		t.Error("restricted contact number should not be callable")
	}
	if p := nums["09190000001"]; p.Callable() {
		t.Error("old register number should not be callable")
	}
	if p := nums["09350000001"]; !p.IsDefault || !p.Callable() {
		t.Errorf("default contact mobile = %+v", p)
	}

	s3, err := st.Seller(ctx, 3)
	if err != nil {
		t.Fatal(err)
	}
	if s3.ProfileStatus != "not_found" || s3.Phone != "" {
		t.Fatalf("seller 3 = %+v", s3)
	}
	// Seller 3 has no number: it still gets a case (as before enrichment), and the run says so.
	if !run.Error.Valid || !strings.Contains(run.Error.String, "1 سلر هیچ شمارهٔ تماسی ندارد") {
		t.Errorf("run note = %q, want the no-phone count", run.Error.String)
	}

	// Fresh profiles are not fetched again: the run still works after the contact tables are gone.
	mustExec(t, st.DB, `RENAME TABLE marketplace_sellers TO ms_hidden`)
	if _, err := e.RunScenario(ctx, scID, "manual", 0); err != nil {
		t.Fatalf("second run should reuse stored profiles: %v", err)
	}
	// A new seller needs a lookup; when the lookup fails nothing is imported.
	mustExec(t, st.DB, `INSERT INTO it_cand VALUES (4,'four')`)
	if _, err := e.RunScenario(ctx, scID, "manual", 0); err == nil {
		t.Fatal("run should fail when the contact lookup fails")
	}
	var n int
	st.DB.QueryRow(`SELECT COUNT(*) FROM sellers WHERE seller_id = 4`).Scan(&n)
	if n != 0 {
		t.Error("seller 4 imported although its profile lookup failed")
	}
}

func TestIntegrationRecoverMissingProfiles(t *testing.T) {
	dsn := os.Getenv("HT_TEST_DSN")
	if dsn == "" {
		t.Skip("HT_TEST_DSN not set")
	}
	if !regexp.MustCompile("/[^/?]*test[^/?]*(\\?|$)").MatchString(dsn) {
		t.Fatal("refusing to use a non-test database")
	}
	ctx := context.Background()
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.DB.Close()
	resetDB(t, st.DB)
	if _, err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HT_SRC_RECOVERY_TEST", dsn)
	tz, _ := time.LoadLocation("Asia/Tehran")
	e := New(st, sources.New(st), tz, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := e.RecoverMissingProfiles(ctx); !errors.Is(err, ErrRecoverySourceUnavailable) {
		t.Fatalf("recovery with no source: %v", err)
	}
	srcID, err := st.SaveSource(ctx, store.DataSource{Name: "recovery", Kind: "mysql", DSNEnv: "HT_SRC_RECOVERY_TEST", TimeoutSec: 20, MaxRows: 100, Active: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, SettingContactSource, strconv.FormatInt(srcID, 10)); err != nil {
		t.Fatal(err)
	}
	// A divide-free, bounded local lookup. Seller 2 being in the source must not overwrite the existing name.
	query := "SELECT seller_id, business_name, register_phone FROM it_recovery WHERE seller_id IN (:seller_ids)"
	if err := st.SetSetting(ctx, SettingContactSQL, query); err != nil {
		t.Fatal(err)
	}
	mustExec(t, st.DB, "CREATE TABLE it_recovery (seller_id BIGINT PRIMARY KEY, business_name VARCHAR(50), register_phone VARCHAR(12))")
	mustExec(t, st.DB, "INSERT INTO it_recovery VALUES (1,'Recovered','09120000001'),(2,'Do not copy','09120000002'),(3,'Do not copy','09120000003'),(4,'Do not copy','09120000004'),(6,'','')")
	mustExec(t, st.DB, "INSERT INTO sellers (seller_id,name,owner_name,phone,segment,created_at,updated_at) VALUES (1,'','','','HS',UTC_TIMESTAMP(),UTC_TIMESTAMP()),(2,'Existing','','','',UTC_TIMESTAMP(),UTC_TIMESTAMP()),(3,'','Existing owner','','',UTC_TIMESTAMP(),UTC_TIMESTAMP()),(4,'','','','',UTC_TIMESTAMP(),UTC_TIMESTAMP()),(5,'','','','',UTC_TIMESTAMP(),UTC_TIMESTAMP()),(6,'','','','',UTC_TIMESTAMP(),UTC_TIMESTAMP())")
	mustExec(t, st.DB, "INSERT INTO seller_phones (seller_id,kind,number) VALUES (4,'mobile','09120000004')")

	result, err := e.RecoverMissingProfiles(ctx)
	if err != nil || result.Checked != 3 || result.Recovered != 1 || result.Unavailable != 2 {
		t.Fatalf("result = %+v, error = %v", result, err)
	}
	seller, err := st.Seller(ctx, 1)
	if err != nil || seller.Name != "Recovered" || seller.Phone != "09120000001" || seller.Segment != "HS" {
		t.Fatalf("recovered seller = %+v, error = %v", seller, err)
	}
	seller, err = st.Seller(ctx, 2)
	if err != nil || seller.Name != "Existing" || seller.Phone != "" || seller.ProfileFetchedAt.Valid {
		t.Fatalf("existing seller = %+v, error = %v", seller, err)
	}
	phones, err := st.SellerPhones(ctx, 4)
	if err != nil || len(phones) != 1 || phones[0].Number != "09120000004" {
		t.Fatalf("existing phones = %+v, error = %v", phones, err)
	}

	// A later run can recover a previously absent seller without looking up the already recovered seller.
	mustExec(t, st.DB, "UPDATE it_recovery SET business_name='Do not overwrite' WHERE seller_id=1")
	mustExec(t, st.DB, "INSERT INTO it_recovery VALUES (5,'Found later','09120000005')")
	// Right after a recovery, another click does not query the seller database again.
	if result, err := e.RecoverMissingProfiles(ctx); !errors.Is(err, ErrRecoveryTooSoon) || result.Checked != 0 {
		t.Fatalf("second recovery within the gap: %+v, %v", result, err)
	}
	if err := st.SetSetting(ctx, "last_profile_recovery_at", ""); err != nil {
		t.Fatal(err)
	}
	result, err = e.RecoverMissingProfiles(ctx)
	if err != nil || result.Checked != 2 || result.Recovered != 1 || result.Unavailable != 1 {
		t.Fatalf("retry result = %+v, error = %v", result, err)
	}
	seller, err = st.Seller(ctx, 1)
	if err != nil || seller.Name != "Recovered" {
		t.Fatalf("retry replaced an existing profile: %+v, error = %v", seller, err)
	}

	// The lookup can finish after a different writer has already filled the seller.
	mustExec(t, st.DB, "INSERT INTO sellers (seller_id,name,created_at,updated_at) VALUES (7,'',UTC_TIMESTAMP(),UTC_TIMESTAMP())")
	pending, err := st.MissingProfileIDs(ctx, 6, ContactBatch)
	if err != nil || len(pending) != 1 || pending[0] != 7 {
		t.Fatalf("selection before concurrent fill: %v, %v", pending, err)
	}
	mustExec(t, st.DB, "UPDATE sellers SET name='Filled during lookup' WHERE seller_id=7")
	if err := st.Tx(ctx, func(tx *sql.Tx) error {
		saved, err := store.SaveMissingProfile(ctx, tx, store.SellerProfile{SellerID: 7, Found: true, Name: "Late result"})
		if saved {
			t.Error("saved a profile that was filled while the source query ran")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	seller, err = st.Seller(ctx, 7)
	if err != nil || seller.Name != "Filled during lookup" {
		t.Fatalf("concurrent profile = %+v, error = %v", seller, err)
	}
}
