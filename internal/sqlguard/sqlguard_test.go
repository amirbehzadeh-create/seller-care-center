package sqlguard

import (
	"reflect"
	"testing"
)

func TestValidate(t *testing.T) {
	ok := []string{
		"SELECT 1",
		"select * from t;",
		"  -- comment\nWITH a AS (SELECT 1) SELECT * FROM a",
		"SELECT 'a;b' AS x",
		"/* lead */ SELECT \"x;\" ",
		"SELECT 1 -- trailing ; comment",
	}
	for _, s := range ok {
		if err := Validate(s); err != nil {
			t.Errorf("expected ok for %q: %v", s, err)
		}
	}
	bad := []string{
		"",
		"DELETE FROM t",
		"SELECT 1; DELETE FROM t",
		"UPDATE t SET a=1",
		"SELECT * FROM t FOR UPDATE",
		"SELECT SLEEP(10)",
		"SELECT * INTO OUTFILE '/tmp/x' FROM t",
		"SELECT 'unterminated",
		"/* open comment SELECT 1",
	}
	for _, s := range bad {
		if err := Validate(s); err == nil {
			t.Errorf("expected error for %q", s)
		}
	}
}

func TestBind(t *testing.T) {
	q, args, err := Bind("SELECT * FROM t WHERE a = :x AND b > :y AND c = ':x' -- :z\n AND d = :x AND e::int = 1",
		map[string]any{"x": 1, "y": "2"})
	if err != nil {
		t.Fatal(err)
	}
	want := "SELECT * FROM t WHERE a = ? AND b > ? AND c = ':x' -- :z\n AND d = ? AND e::int = 1"
	if q != want {
		t.Fatalf("got  %q\nwant %q", q, want)
	}
	if !reflect.DeepEqual(args, []any{1, "2", 1}) {
		t.Fatalf("args %v", args)
	}
}

func TestBindMissing(t *testing.T) {
	_, _, err := Bind("SELECT :a, :b", map[string]any{"a": 1})
	if err == nil {
		t.Fatal("expected missing param error")
	}
}

func TestNames(t *testing.T) {
	got := Names("SELECT :seller_id, ':nope', :as_of /* :hidden */ , :seller_id, x::int")
	if !reflect.DeepEqual(got, []string{"as_of", "seller_id"}) {
		t.Fatalf("got %v", got)
	}
}

func TestBindList(t *testing.T) {
	q, args, err := Bind("SELECT 1 FROM t WHERE id IN (:ids) AND d = :d", map[string]any{"ids": []int64{7, 8, 9}, "d": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if q != "SELECT 1 FROM t WHERE id IN (?, ?, ?) AND d = ?" || len(args) != 4 || args[0] != int64(7) || args[3] != "x" {
		t.Fatalf("got %q %v", q, args)
	}
	if _, _, err := Bind("SELECT :ids", map[string]any{"ids": []int64{}}); err == nil {
		t.Fatal("empty list must be refused")
	}
}
