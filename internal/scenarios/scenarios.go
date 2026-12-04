// Package scenarios holds the call scenarios as code: their queries (SQL files in sql/), the order of
// steps across data sources, the recheck query and the readable summary an agent sees on a case.
//
// The admin panel cannot edit a scenario's queries; it only changes its settings (active, priority,
// schedule, thresholds, call script, deadline). A query change is a code change with tests and review,
// because these queries run against the company's production databases.
package scenarios

import (
	"embed"
	"fmt"
	"sort"
	"strings"
)

//go:embed sql/*.sql
var sqlFiles embed.FS

// SQL returns an embedded query file (panics if it is missing: a programming error caught by tests).
func SQL(name string) string {
	b, err := sqlFiles.ReadFile("sql/" + name)
	if err != nil {
		panic(fmt.Sprintf("scenarios: missing sql/%s", name))
	}
	return string(b)
}

// Source roles: a step names the kind of database it needs; the admin maps each role to a data source.
const (
	RoleAdService   = "adservice_clickhouse"
	RoleMarketplace = "marketplace_mysql"
	RoleShared      = "shared_mysql"
	RoleDemo        = "demo"
)

// RoleNames are the Persian labels of the roles, in display order.
var RoleNames = []struct{ Key, Label string }{
	{RoleAdService, "ClickHouse ادسرویس (تراکنش‌های کیف پول، خرج)"},
	{RoleMarketplace, "MySQL مارکت‌پلیس (کیف پول، کارت هدیه، تراکنش‌ها)"},
	{RoleShared, "MySQL مشترک دیجی‌کالا (کمپین‌ها و تاریخچهٔ وضعیت)"},
	{RoleDemo, "دادهٔ نمونهٔ محلی (فقط دمو)"},
}

// RoleLabel returns the Persian label of a role.
func RoleLabel(role string) string {
	for _, r := range RoleNames {
		if r.Key == role {
			return r.Label
		}
	}
	return role
}

// Param is a threshold the admin can change without touching SQL.
type Param struct {
	Key     string
	Label   string
	Unit    string
	Default float64
}

// Missing says what happens to a seller a filter step did not return.
const (
	MissingDrop = "drop" // not returned = does not qualify (default)
	MissingKeep = "keep" // not returned = keep the seller (the step only adds information or excludes)
)

// Step is one query. The first step of a scenario finds the candidates (it must return seller_id);
// every further step runs on the remaining sellers with :seller_ids and filters or annotates them.
type Step struct {
	Name    string // what the step checks, in Persian
	Role    string
	File    string // sql/<File>
	Query   string // inline SQL instead of File (tests)
	Missing string // filter steps only: MissingDrop (default) or MissingKeep
	// Keep is an optional extra condition on the values a filter step returned for a seller.
	Keep func(v Values) bool
	// KeepText describes Keep for the admin page.
	KeepText string
}

// SQL is the step's query.
func (s Step) SQL() string {
	if s.Query != "" {
		return s.Query
	}
	return SQL(s.File)
}

// Definition is one scenario.
type Definition struct {
	Code        string
	Name        string
	Description string
	// Defaults for a newly created scenario row; afterwards the admin owns these settings.
	Priority           int
	ScheduleKind       string // manual | daily | monthly_jalali
	ScheduleTime       string
	ScheduleDay        int
	SignalTTLDays      int
	AutoResolveMissing bool
	CallScript         string

	Params  []Param
	Steps   []Step
	Recheck *Step
	// Summary turns the stored evidence of a reason into the lines an agent reads before calling.
	Summary func(v Values) []Line
	Demo    bool
	// StartActive makes a newly created scenario row active (demo only; real scenarios start inactive).
	StartActive bool
}

// DefaultParams returns the default thresholds.
func (d *Definition) DefaultParams() map[string]any {
	m := map[string]any{}
	for _, p := range d.Params {
		if p.Default == float64(int64(p.Default)) {
			m[p.Key] = int64(p.Default)
		} else {
			m[p.Key] = p.Default
		}
	}
	return m
}

// Roles lists the source roles the scenario needs (steps and recheck), without duplicates.
func (d *Definition) Roles() []string {
	seen := map[string]bool{}
	var out []string
	add := func(r string) {
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	for _, s := range d.Steps {
		add(s.Role)
	}
	if d.Recheck != nil {
		add(d.Recheck.Role)
	}
	return out
}

// Snapshot is the text of every query, stored with each scenario version for traceability.
func (d *Definition) Snapshot() (candidate, recheck string) {
	var b strings.Builder
	for i, s := range d.Steps {
		fmt.Fprintf(&b, "-- step %d (%s): %s\n%s\n", i+1, s.Role, s.Name, strings.TrimSpace(s.SQL()))
	}
	if d.Recheck != nil {
		recheck = fmt.Sprintf("-- recheck (%s)\n%s", d.Recheck.Role, strings.TrimSpace(d.Recheck.SQL()))
	}
	return b.String(), recheck
}

// Values are one reason's evidence values by column name (first evidence row), plus "segment".
type Values map[string]string

// Line is one line of a reason summary.
type Line struct {
	Label  string
	Value  string
	Strong bool
}

// Registry is the set of scenarios known to this build.
type Registry struct {
	defs   []*Definition
	byCode map[string]*Definition
}

// NewRegistry builds a registry; codes must be unique.
func NewRegistry(defs ...*Definition) *Registry {
	r := &Registry{byCode: map[string]*Definition{}}
	for _, d := range defs {
		if _, dup := r.byCode[d.Code]; dup {
			panic("scenarios: duplicate code " + d.Code)
		}
		r.byCode[d.Code] = d
		r.defs = append(r.defs, d)
	}
	sort.SliceStable(r.defs, func(i, j int) bool { return r.defs[i].Priority < r.defs[j].Priority })
	return r
}

// Get returns the definition of a code, or nil.
func (r *Registry) Get(code string) *Definition {
	if r == nil {
		return nil
	}
	return r.byCode[code]
}

// All returns every definition (by default priority).
func (r *Registry) All() []*Definition {
	if r == nil {
		return nil
	}
	return r.defs
}

// Default is the production set, plus the demo scenarios when demo is true (local demo data only).
func Default(demo bool) *Registry {
	defs := []*Definition{Call08(), Call10(), Call03()}
	if demo {
		defs = append(defs, DemoDefinitions()...)
	}
	return NewRegistry(defs...)
}
