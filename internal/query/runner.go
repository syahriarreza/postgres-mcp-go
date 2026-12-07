// Package query runs untrusted, AI-written SQL against PostgreSQL behind
// several independent guardrails.
//
// No single layer is trusted on its own:
//
//  1. Check (application): exactly one statement, starting with SELECT, WITH,
//     VALUES or TABLE; comments and string literals cannot hide extra
//     statements.
//  2. Extended query protocol: PostgreSQL itself refuses more than one
//     statement per request.
//  3. DECLARE CURSOR: PostgreSQL only accepts plain queries here and rejects
//     data-modifying CTEs and SELECT INTO.
//  4. BEGIN READ ONLY: any write that slips through, including writes made by
//     functions such as nextval(), fails inside the database.
//  5. ROLLBACK, always: nothing a query does, including SET and set_config,
//     outlives the call.
//  6. SET LOCAL statement_timeout, backed by a client-side deadline.
//  7. FETCH max_rows+1: the server never sends more rows than are returned.
//
// Operators should additionally connect with a database role that only has
// SELECT privileges; see the README.
package query

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// ErrReadOnly is returned when the database rejects a query because it tried
// to write.
var ErrReadOnly = errors.New("write rejected: the server is read-only")

// ErrTimeout is returned when a query exceeds the statement timeout.
var ErrTimeout = errors.New("query exceeded the statement timeout")

const (
	cursorName = "pgmcp_query"

	// clientGrace is how much longer than the statement timeout the client
	// waits before abandoning the query itself, in case the server-side
	// timeout is not enforced (for example by a misconfigured pooler).
	clientGrace = 2 * time.Second

	// PostgreSQL error codes handled specially.
	codeQueryCanceled = "57014"
	codeReadOnlyTx    = "25006"
	codeNotSupported  = "0A000"
)

// Beginner starts transactions. *pgxpool.Pool and *pgx.Conn satisfy it.
type Beginner interface {
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
}

// Runner executes read-only queries with a row limit and a statement timeout.
type Runner struct {
	db      Beginner
	maxRows int
	timeout time.Duration
}

// NewRunner returns a Runner that returns at most maxRows rows per query and
// cancels queries that run longer than timeout.
func NewRunner(db Beginner, maxRows int, timeout time.Duration) *Runner {
	return &Runner{db: db, maxRows: maxRows, timeout: timeout}
}

// MaxRows returns the maximum number of rows returned per query.
func (r *Runner) MaxRows() int { return r.maxRows }

// Timeout returns the statement timeout.
func (r *Runner) Timeout() time.Duration { return r.timeout }

// Result is the outcome of a query.
type Result struct {
	Columns []string `json:"columns" jsonschema:"column names, in result order"`
	// Rows holds one array per row, aligned with Columns. Numbers, booleans
	// and JSON values keep their JSON type; NULL is null; every other type
	// (dates, text, uuid, numeric NaN, ...) is its PostgreSQL text form.
	Rows      [][]any `json:"rows" jsonschema:"result rows; each row is an array of values aligned with columns"`
	RowCount  int     `json:"row_count" jsonschema:"number of rows returned"`
	Truncated bool    `json:"truncated" jsonschema:"true when the query produced more rows than the server limit and the rest were dropped"`
	Notice    string  `json:"notice,omitempty" jsonschema:"explains a truncated result"`
}

// Run validates sql with Check and executes it under the guardrails described
// in the package documentation.
func (r *Runner) Run(ctx context.Context, sql string) (*Result, error) {
	stmt, err := Check(sql)
	if err != nil {
		return nil, err
	}
	return r.run(ctx, stmt)
}

// run executes a statement that already passed Check.
func (r *Runner) run(ctx context.Context, stmt string) (*Result, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout+clientGrace)
	defer cancel()

	tx, err := r.begin(ctx)
	if err != nil {
		return nil, r.explain(err)
	}
	defer rollback(tx)

	// ExecParams always uses the extended query protocol, which carries a
	// single statement. (pgx's Exec without arguments would fall back to the
	// simple protocol, which accepts several.)
	pg := tx.Conn().PgConn()
	declare := "DECLARE " + cursorName + " NO SCROLL CURSOR FOR " + stmt
	if _, err := pg.ExecParams(ctx, declare, nil, nil, nil, nil).Close(); err != nil {
		return nil, r.explain(err)
	}

	// Results are requested in text format so every type, including enums
	// and extension types, can be returned without a Go decoder.
	fetch := "FETCH FORWARD " + strconv.Itoa(r.maxRows+1) + " FROM " + cursorName
	rr := pg.ExecParams(ctx, fetch, nil, nil, nil, nil)
	res := &Result{Rows: [][]any{}}
	for rr.NextRow() {
		res.Rows = append(res.Rows, decodeRow(rr.FieldDescriptions(), rr.Values()))
	}
	fields := rr.FieldDescriptions()
	if _, err := rr.Close(); err != nil {
		return nil, r.explain(err)
	}

	res.Columns = make([]string, len(fields))
	for i, f := range fields {
		res.Columns[i] = f.Name
	}
	if len(res.Rows) > r.maxRows {
		res.Rows = res.Rows[:r.maxRows]
		res.Truncated = true
		res.Notice = fmt.Sprintf("The query returned more than %d rows; only the first %d are shown. "+
			"Use WHERE, aggregates or LIMIT to narrow the result.", r.maxRows, r.maxRows)
	}
	res.RowCount = len(res.Rows)
	return res, nil
}

// begin opens a READ ONLY transaction with a transaction-scoped statement
// timeout.
func (r *Runner) begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	// The value is an integer we format ourselves (milliseconds), never user
	// input. SET LOCAL ends with the transaction.
	setTimeout := "SET LOCAL statement_timeout = " + strconv.FormatInt(r.timeout.Milliseconds(), 10)
	if _, err := tx.Exec(ctx, setTimeout); err != nil {
		rollback(tx)
		return nil, err
	}
	return tx, nil
}

// rollback ends tx. It uses its own context because the query context may
// already be cancelled; if the rollback fails, pgx closes the connection
// instead of returning it to the pool.
func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = tx.Rollback(ctx)
}

// explain turns a database error into a message that tells the AI client
// what went wrong and what to do about it.
func (r *Runner) explain(err error) error {
	var pgErr *pgconn.PgError
	switch {
	case errors.As(err, &pgErr):
		switch {
		case pgErr.Code == codeQueryCanceled && strings.Contains(pgErr.Message, "statement timeout"):
			return fmt.Errorf("%w of %s and was cancelled; add filters or aggregates to make it cheaper", ErrTimeout, r.timeout)
		case pgErr.Code == codeReadOnlyTx:
			return fmt.Errorf("%w (%s)", ErrReadOnly, pgErr.Message)
		case pgErr.Code == codeNotSupported && strings.Contains(pgErr.Message, "data-modifying"):
			return fmt.Errorf("%w: data-modifying statements in WITH are not allowed", ErrReadOnly)
		}
		msg := fmt.Sprintf("query failed: %s (SQLSTATE %s)", pgErr.Message, pgErr.Code)
		if pgErr.Hint != "" {
			msg += "; hint: " + pgErr.Hint
		}
		return errors.New(msg)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w of %s and was abandoned", ErrTimeout, r.timeout)
	case errors.Is(err, context.Canceled):
		return errors.New("query cancelled by the client")
	}
	return fmt.Errorf("query failed: %w", err)
}

// decodeRow converts a text-format row into JSON-friendly values.
func decodeRow(fields []pgconn.FieldDescription, values [][]byte) []any {
	row := make([]any, len(values))
	for i, v := range values {
		row[i] = decodeValue(fields[i].DataTypeOID, v)
	}
	return row
}

// decodeValue converts one text-format value. Integers, finite floats and
// numerics become JSON numbers, booleans become JSON booleans, json and jsonb
// are embedded as JSON, NULL becomes nil, and everything else stays text.
func decodeValue(oid uint32, raw []byte) any {
	if raw == nil {
		return nil
	}
	s := string(raw)
	switch oid {
	case pgtype.BoolOID:
		return s == "t"
	case pgtype.Int2OID, pgtype.Int4OID, pgtype.Int8OID, pgtype.OIDOID:
		return json.Number(s)
	case pgtype.Float4OID, pgtype.Float8OID, pgtype.NumericOID:
		switch s {
		case "NaN", "Infinity", "-Infinity":
			return s // not representable as a JSON number
		}
		return json.Number(s)
	case pgtype.JSONOID, pgtype.JSONBOID:
		return json.RawMessage(s)
	}
	return s
}
