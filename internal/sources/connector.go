package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"htcrm/internal/sqlguard"
	"htcrm/internal/store"
)

// KindConnector is a source that is not reached directly: each query is handed to a local
// connector program (the DK data connector on the analyst's laptop), which holds the credentials,
// accepts only pinned query texts and returns the rows. The app never sees a DSN for it.
// DataSource.DSNEnv holds the connector's source alias for this kind.
const KindConnector = "connector"

// Environment variables that point at the connector program (absolute paths).
const (
	EnvConnectorPython = "HT_CONNECTOR_PYTHON"
	EnvConnectorScript = "HT_CONNECTOR_SCRIPT"
)

// ErrNotSent means the connector could not reach the database, so the query was never executed.
// Only this kind of failure may be retried automatically; an unknown outcome must not be.
var ErrNotSent = errors.New("query not sent")

var connectorAlias = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

type connectorRequest struct {
	Alias          string         `json:"alias"`
	SQL            string         `json:"sql"`
	Params         map[string]any `json:"params"`
	MaxRows        int            `json:"max_rows"`
	TimeoutSeconds int            `json:"timeout_seconds"`
}

type connectorResponse struct {
	Status    string     `json:"status"`
	Columns   []string   `json:"columns"`
	Rows      [][]string `json:"rows"`
	Truncated bool       `json:"truncated"`
	Receipt   string     `json:"receipt"`
	Phase     string     `json:"phase"`
	Code      string     `json:"code"`
}

// maxConnectorOutput bounds what is read back from the connector (20,000 rows of a wide query fit easily).
const maxConnectorOutput = 128 << 20

func (e *Executor) queryConnector(ctx context.Context, src *store.DataSource, query string, params map[string]any) (*Result, error) {
	if !connectorAlias.MatchString(src.DSNEnv) {
		return nil, fmt.Errorf("نام منبع کانکتور %q مجاز نیست", src.DSNEnv)
	}
	py, script := e.getenv(EnvConnectorPython), e.getenv(EnvConnectorScript)
	if !filepath.IsAbs(py) || !filepath.IsAbs(script) {
		return nil, fmt.Errorf("مسیر کانکتور (%s و %s) باید مسیر کامل باشد", EnvConnectorPython, EnvConnectorScript)
	}
	// Bind only to check that every placeholder has a value; the connector binds the pinned text itself.
	if _, _, err := sqlguard.Bind(query, params); err != nil {
		return nil, err
	}
	timeout := time.Duration(src.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	maxRows := src.MaxRows
	if maxRows <= 0 {
		maxRows = 20000
	}
	body, err := json.Marshal(connectorRequest{Alias: src.DSNEnv, SQL: query, Params: params, MaxRows: maxRows, TimeoutSeconds: int(timeout.Seconds())})
	if err != nil {
		return nil, err
	}

	// One connector query at a time on this machine (the connector also locks).
	e.connMu.Lock()
	defer e.connMu.Unlock()

	cctx, cancel := context.WithTimeout(ctx, timeout+60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, py, script, "exec")
	cmd.Stdin = bytes.NewReader(body)
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: maxConnectorOutput}
	cmd.Stderr = io.Discard // never surface connector internals (hosts, users) in the app
	start := time.Now()
	runErr := cmd.Run()
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		return nil, fmt.Errorf("کانکتور برای منبع %s بیش از %d ثانیه طول کشید و متوقف شد", src.Name, int(timeout.Seconds()))
	}
	var resp connectorResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		if runErr != nil {
			return nil, fmt.Errorf("کانکتور برای منبع %s اجرا نشد (%v)", src.Name, runErr)
		}
		return nil, fmt.Errorf("پاسخ کانکتور برای منبع %s خوانا نبود", src.Name)
	}
	if resp.Status != "ok" {
		err := fmt.Errorf("کانکتور منبع %s: %s (%s)", src.Name, resp.Code, resp.Phase)
		if resp.Phase == "connect" {
			return nil, fmt.Errorf("%w: %w", ErrNotSent, err)
		}
		return nil, err
	}
	for _, r := range resp.Rows {
		if len(r) != len(resp.Columns) {
			return nil, fmt.Errorf("پاسخ کانکتور برای منبع %s ناسازگار بود", src.Name)
		}
	}
	return &Result{Columns: resp.Columns, Rows: resp.Rows, Truncated: resp.Truncated, Duration: time.Since(start)}, nil
}

type limitedWriter struct {
	w io.Writer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if len(p) > l.n {
		return 0, errors.New("connector output too large")
	}
	l.n -= len(p)
	return l.w.Write(p)
}
