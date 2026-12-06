package store

import (
	"io/fs"
	"strings"
	"testing"
)

func TestSplitMigrations(t *testing.T) {
	entries, _ := fs.ReadDir(migrationFS, "migrations")
	total := 0
	for _, e := range entries {
		body, _ := migrationFS.ReadFile("migrations/" + e.Name())
		stmts := splitStatements(string(body))
		for _, s := range stmts {
			if strings.HasSuffix(strings.TrimSpace(s), ";") {
				t.Errorf("%s: statement still ends with ';'", e.Name())
			}
			first := strings.ToUpper(strings.Fields(s)[0])
			switch first {
			case "CREATE", "INSERT", "ALTER", "UPDATE":
			default:
				t.Errorf("%s: unexpected statement start %q", e.Name(), first)
			}
		}
		total += len(stmts)
	}
	// 001: 17 CREATE TABLE; 002: 4 INSERT; 003: ALTER, UPDATE, ALTER; 004: UPDATE; 005: ALTER, CREATE;
	// 006: ALTER, UPDATE.
	if total != 31 {
		t.Fatalf("expected 31 statements, got %d", total)
	}
}

func TestNormalizeDSN(t *testing.T) {
	d := NormalizeDSN("u:p@tcp(h:3306)/db")
	for _, want := range []string{"parseTime=true", "loc=UTC", "charset=utf8mb4", "time_zone="} {
		if !strings.Contains(d, want) {
			t.Errorf("missing %s in %s", want, d)
		}
	}
	d = NormalizeDSN("u:p@tcp(h:3306)/db?parseTime=false")
	if strings.Count(d, "parseTime") != 1 {
		t.Errorf("existing option must be kept: %s", d)
	}
}
