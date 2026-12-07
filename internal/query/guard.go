package query

import (
	"errors"
	"fmt"
	"strings"
)

// ErrNotAllowed is returned by Check when the input is not a single read-only
// query. It is the first guardrail; the database enforces the others.
var ErrNotAllowed = errors.New("query not allowed")

// allowedLeadingKeywords are the statement types that can only read data.
// They are also exactly the statements PostgreSQL accepts in DECLARE CURSOR,
// which the Runner relies on.
var allowedLeadingKeywords = map[string]bool{
	"SELECT": true,
	"WITH":   true,
	"VALUES": true,
	"TABLE":  true,
}

// Check validates that sql is exactly one statement that starts with SELECT,
// WITH, VALUES or TABLE, and returns that statement without trailing
// semicolons and whitespace.
//
// Check understands PostgreSQL comments (including nested block comments),
// string literals (standard, E-prefixed escape strings and dollar-quoted
// strings) and quoted identifiers, so keywords and semicolons hidden inside
// them are not mistaken for statements. It is deliberately not a full SQL parser: a
// data-modifying CTE such as "WITH d AS (DELETE ...) SELECT ..." passes Check
// and is stopped by the database layers of the Runner instead.
func Check(sql string) (string, error) {
	stmts, err := split(sql)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNotAllowed, err)
	}
	switch len(stmts) {
	case 0:
		return "", fmt.Errorf("%w: the query is empty", ErrNotAllowed)
	case 1:
	default:
		return "", fmt.Errorf("%w: multiple statements are not allowed; send a single query", ErrNotAllowed)
	}

	st := stmts[0]
	if !allowedLeadingKeywords[st.keyword] {
		got := st.keyword
		if got == "" {
			got = "a statement that does not start with a keyword"
		}
		return "", fmt.Errorf("%w: only read-only queries starting with SELECT, WITH, VALUES or TABLE are allowed, got %s",
			ErrNotAllowed, got)
	}
	return sql[st.start:st.end], nil
}

// statement is one semicolon-separated statement found by split.
type statement struct {
	start, end int    // byte range from the first to the last token
	keyword    string // first keyword, upper-cased, after any opening parentheses
}

// split tokenizes sql just enough to find statement boundaries and the leading
// keyword of each statement. Statements without any token (for example the
// empty statement after a trailing semicolon) are dropped.
func split(sql string) ([]statement, error) {
	var (
		stmts   []statement
		cur     statement
		started bool // cur has at least one token
		decided bool // cur.keyword is final
	)
	// token records a token occupying sql[from:to]. word is the upper-cased
	// identifier or keyword, or "" for any other token.
	token := func(from, to int, word string) {
		if !started {
			cur.start, started = from, true
		}
		cur.end = to
		if decided {
			return
		}
		switch {
		case word != "":
			cur.keyword, decided = word, true
		case sql[from:to] != "(":
			decided = true // starts with something other than a keyword
		}
	}

	for i := 0; i < len(sql); {
		c := sql[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v':
			i++

		case c == '-' && strings.HasPrefix(sql[i:], "--"):
			if nl := strings.IndexByte(sql[i:], '\n'); nl >= 0 {
				i += nl + 1
			} else {
				i = len(sql)
			}

		case c == '/' && strings.HasPrefix(sql[i:], "/*"):
			end, err := skipBlockComment(sql, i)
			if err != nil {
				return nil, err
			}
			i = end

		case c == ';':
			if started {
				stmts = append(stmts, cur)
			}
			cur, started, decided = statement{}, false, false
			i++

		case c == '\'':
			end, err := skipString(sql, i, false)
			if err != nil {
				return nil, err
			}
			token(i, end, "")
			i = end

		case c == '"':
			end, err := skipQuoted(sql, i, '"', "quoted identifier")
			if err != nil {
				return nil, err
			}
			token(i, end, "")
			i = end

		case c == '$':
			if tag, ok := dollarTag(sql[i:]); ok {
				closing := strings.Index(sql[i+len(tag):], tag)
				if closing < 0 {
					return nil, errors.New("unterminated dollar-quoted string")
				}
				end := i + len(tag) + closing + len(tag)
				token(i, end, "")
				i = end
			} else {
				token(i, i+1, "") // a parameter placeholder such as $1
				i++
			}

		case isIdentStart(c):
			j := i + 1
			for j < len(sql) && isIdentChar(sql[j]) {
				j++
			}
			word := sql[i:j]
			if (word == "E" || word == "e") && j < len(sql) && sql[j] == '\'' {
				// E'...' escape string: backslash escapes the next character.
				end, err := skipString(sql, j, true)
				if err != nil {
					return nil, err
				}
				token(i, end, "")
				i = end
				continue
			}
			token(i, j, strings.ToUpper(word))
			i = j

		default:
			token(i, i+1, "")
			i++
		}
	}
	if started {
		stmts = append(stmts, cur)
	}
	return stmts, nil
}

// skipBlockComment returns the index just past the block comment starting at
// i. PostgreSQL block comments nest.
func skipBlockComment(sql string, i int) (int, error) {
	depth := 0
	for i < len(sql) {
		switch {
		case strings.HasPrefix(sql[i:], "/*"):
			depth++
			i += 2
		case strings.HasPrefix(sql[i:], "*/"):
			depth--
			i += 2
			if depth == 0 {
				return i, nil
			}
		default:
			i++
		}
	}
	return 0, errors.New("unterminated block comment")
}

// skipString returns the index just past the single-quoted string starting at
// i. Two consecutive quotes are an escaped quote; with backslashEscapes, a
// backslash also escapes the next character.
func skipString(sql string, i int, backslashEscapes bool) (int, error) {
	for j := i + 1; j < len(sql); j++ {
		switch sql[j] {
		case '\\':
			if backslashEscapes {
				j++
			}
		case '\'':
			if j+1 < len(sql) && sql[j+1] == '\'' {
				j++
				continue
			}
			return j + 1, nil
		}
	}
	return 0, errors.New("unterminated string literal")
}

// skipQuoted returns the index just past the text quoted with q starting at
// i, where a doubled q is an escaped q.
func skipQuoted(sql string, i int, q byte, what string) (int, error) {
	for j := i + 1; j < len(sql); j++ {
		if sql[j] == q {
			if j+1 < len(sql) && sql[j+1] == q {
				j++
				continue
			}
			return j + 1, nil
		}
	}
	return 0, fmt.Errorf("unterminated %s", what)
}

// dollarTag reports whether s starts with a dollar-quote opening tag such as
// $$ or $body$, and returns the tag.
func dollarTag(s string) (string, bool) {
	if len(s) < 2 {
		return "", false
	}
	if s[1] == '$' {
		return "$$", true
	}
	if !isIdentStart(s[1]) {
		return "", false // e.g. $1, a positional parameter
	}
	for j := 2; j < len(s); j++ {
		switch {
		case s[j] == '$':
			return s[:j+1], true
		case !isIdentChar(s[j]):
			return "", false
		}
	}
	return "", false
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

func isIdentChar(c byte) bool {
	return isIdentStart(c) || c >= '0' && c <= '9' || c == '$'
}
