// Package sqlguard validates admin-written read queries and binds named parameters.
//
// It is a first line of defence only. The real protection for source databases is:
// a read-only database user, a read-only transaction, server-side execution time limits,
// a row cap and one query at a time per source (see package sources).
package sqlguard

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var forbidden = regexp.MustCompile(`(?i)\b(INTO\s+OUTFILE|INTO\s+DUMPFILE|FOR\s+UPDATE|LOCK\s+IN\s+SHARE\s+MODE|SLEEP\s*\(|BENCHMARK\s*\(|GET_LOCK\s*\()`)

// scan walks sql and calls emit for every character outside string literals and comments,
// passing the position. Comments are reported as a single space so tokens stay separated.
// It returns the "code only" text (strings replaced by ” and comments removed).
func codeOnly(sql string) (string, error) {
	var b strings.Builder
	n := len(sql)
	for i := 0; i < n; i++ {
		c := sql[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for ; j < n; j++ {
				if sql[j] == '\\' && c != '`' {
					j++
					continue
				}
				if sql[j] == c {
					if j+1 < n && sql[j+1] == c { // doubled quote escape
						j++
						continue
					}
					break
				}
			}
			if j >= n {
				return "", errors.New("رشتهٔ متنی (quote) در کوئری بسته نشده است")
			}
			b.WriteString("''")
			i = j
		case c == '-' && i+1 < n && sql[i+1] == '-', c == '#':
			for i < n && sql[i] != '\n' {
				i++
			}
			b.WriteByte(' ')
		case c == '/' && i+1 < n && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				return "", errors.New("کامنت /* در کوئری بسته نشده است")
			}
			i = i + 2 + end + 1
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), nil
}

// Validate accepts exactly one SELECT (or WITH ... SELECT) statement.
func Validate(sql string) error {
	code, err := codeOnly(sql)
	if err != nil {
		return err
	}
	code = strings.TrimSpace(code)
	code = strings.TrimSuffix(code, ";")
	code = strings.TrimSpace(code)
	if code == "" {
		return errors.New("کوئری خالی است")
	}
	if strings.Contains(code, ";") {
		return errors.New("فقط یک دستور مجاز است (بیش از یک ; پیدا شد)")
	}
	first := strings.ToUpper(strings.Fields(code)[0])
	if first != "SELECT" && first != "WITH" {
		return fmt.Errorf("فقط دستور SELECT یا WITH مجاز است؛ دستور با %s شروع شده", first)
	}
	if m := forbidden.FindString(code); m != "" {
		return fmt.Errorf("عبارت %q در کوئری مجاز نیست", m)
	}
	return nil
}

var nameRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*`)

// Bind replaces :name placeholders (outside strings and comments) with ? and returns args in order.
// "::" is left untouched. Every placeholder must have a value in params.
// A []int64 value expands to "?, ?, ..." for use inside IN (...); it must not be empty.
func Bind(sql string, params map[string]any) (string, []any, error) {
	var b strings.Builder
	var args []any
	var missing []string
	seenMissing := map[string]bool{}
	n := len(sql)
	for i := 0; i < n; i++ {
		c := sql[i]
		switch {
		case c == '\'' || c == '"' || c == '`':
			j := i + 1
			for ; j < n; j++ {
				if sql[j] == '\\' && c != '`' {
					j++
					continue
				}
				if sql[j] == c {
					if j+1 < n && sql[j+1] == c {
						j++
						continue
					}
					break
				}
			}
			if j >= n {
				j = n - 1
			}
			b.WriteString(sql[i : j+1])
			i = j
		case c == '-' && i+1 < n && sql[i+1] == '-', c == '#':
			start := i
			for i < n && sql[i] != '\n' {
				i++
			}
			b.WriteString(sql[start:i])
			if i < n {
				b.WriteByte('\n')
			}
		case c == '/' && i+1 < n && sql[i+1] == '*':
			end := strings.Index(sql[i+2:], "*/")
			if end < 0 {
				b.WriteString(sql[i:])
				i = n
				continue
			}
			b.WriteString(sql[i : i+2+end+2])
			i = i + 2 + end + 1
		case c == ':' && i+1 < n && sql[i+1] == ':':
			b.WriteString("::")
			i++
		case c == ':' && (i == 0 || sql[i-1] != ':'):
			name := nameRe.FindString(sql[i+1:])
			if name == "" {
				b.WriteByte(c)
				continue
			}
			v, ok := params[name]
			if !ok {
				if !seenMissing[name] {
					missing = append(missing, name)
					seenMissing[name] = true
				}
				b.WriteByte('?')
			} else if list, isList := v.([]int64); isList {
				if len(list) == 0 {
					return "", nil, fmt.Errorf("فهرست پارامتر %s خالی است", name)
				}
				for k, x := range list {
					if k > 0 {
						b.WriteString(", ")
					}
					b.WriteByte('?')
					args = append(args, x)
				}
			} else {
				args = append(args, v)
				b.WriteByte('?')
			}
			i += len(name)
		default:
			b.WriteByte(c)
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return "", nil, fmt.Errorf("مقدار پارامترهای %s تعریف نشده است", strings.Join(missing, "، "))
	}
	return b.String(), args, nil
}

// Names lists the distinct :name placeholders used in sql (outside strings/comments).
func Names(sql string) []string {
	_, _, err := Bind(sql, nil)
	if err == nil {
		return nil
	}
	// Re-scan collecting names (Bind with nil params reports all as missing).
	seen := map[string]bool{}
	var out []string
	code, cerr := codeOnly(sql)
	if cerr != nil {
		return nil
	}
	for i := 0; i < len(code); i++ {
		if code[i] == ':' && i+1 < len(code) && code[i+1] == ':' {
			i++
			continue
		}
		if code[i] == ':' {
			name := nameRe.FindString(code[i+1:])
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}
