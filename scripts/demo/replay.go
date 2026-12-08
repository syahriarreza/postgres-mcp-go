package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// ANSI styles. Only the 16 base colors are used, so the VHS theme decides the
// palette.
const (
	reset  = "\x1b[0m"
	bold   = "\x1b[1m"
	dim    = "\x1b[2m"
	italic = "\x1b[3m"
	red    = "\x1b[31m"
	green  = "\x1b[32m"
	yellow = "\x1b[33m"
	cyan   = "\x1b[36m"
	clear  = "\x1b[H\x1b[2J"

	hideCursor = "\x1b[?25l"
	showCursor = "\x1b[?25h"
)

// Closing is the last line of the replay; docs/demo.tape waits for it.
const Closing = "Let AI assistants read your PostgreSQL, never change it."

type player struct {
	w     *bufio.Writer
	speed float64
	width int
}

func runReplay(args []string) error {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	speed := fs.Float64("speed", 1, "playback speed; 0 prints without delays")
	width := fs.Int("width", 96, "wrap width in columns")
	hold := fs.Duration("hold", 6*time.Second, "time to keep the closing screen before exiting")
	_ = fs.Parse(args)
	if fs.NArg() != 1 {
		return errors.New("replay: expected the transcript file")
	}
	data, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return err
	}
	var tr Transcript
	if err := json.Unmarshal(data, &tr); err != nil {
		return fmt.Errorf("read %s: %w", fs.Arg(0), err)
	}
	if len(tr.Scenes) == 0 {
		return errors.New("replay: transcript has no scenes")
	}
	p := &player{w: bufio.NewWriter(os.Stdout), speed: *speed, width: *width}
	p.play(tr)
	p.pause(*hold)
	p.print(showCursor)
	return nil
}

func (p *player) play(tr Transcript) {
	// A blank first second hides the command that started the replay; the
	// cursor stays hidden until the end.
	p.print(clear + hideCursor)
	p.pause(time.Second)
	for i, sc := range tr.Scenes {
		p.print(clear)
		p.header(tr, i+1, len(tr.Scenes))
		p.print("\n " + green + bold + "❯ " + reset + bold)
		p.typeText(wrapPlain(sc.Prompt, p.width-3, "   "), 28*time.Millisecond)
		p.print(reset + "\n")
		p.pause(700 * time.Millisecond)
		prev := ""
		for _, e := range sc.Events {
			// Consecutive tool calls are grouped without blank lines, so
			// longer scenes still fit on one screen.
			if e.Kind != "tool" || prev != "tool" {
				p.print("\n")
			}
			switch e.Kind {
			case "tool":
				p.tool(e)
			case "text":
				p.stream(renderMarkdown(e.Text, p.width-2), 5*time.Millisecond)
			}
			prev = e.Kind
		}
		p.pause(3500 * time.Millisecond)
	}
	p.print(clear + "\n\n\n   " + bold + "postgres-mcp-go" + reset + "\n\n   " + Closing + "\n\n   " +
		dim + "Every answer above came from a real Claude Code session; every write was refused." + reset + "\n")
}

func (p *player) header(tr Transcript, n, total int) {
	p.print(fmt.Sprintf(" %spostgres-mcp-go demo %d/%d  ·  Claude Code (claude -p, %s)  ·  role mcp_reader, read-only%s\n",
		dim, n, total, tr.Model, reset))
}

func (p *player) tool(e Event) {
	marker := green + "●" + reset
	if e.IsError {
		marker = red + "●" + reset
	}
	var in map[string]any
	_ = json.Unmarshal([]byte(e.Input), &in)
	p.print(" " + marker + " " + bold + e.Tool + reset)
	switch e.Tool {
	case "describe_table":
		name, _ := in["table"].(string)
		if s, _ := in["schema"].(string); s != "" {
			name = s + "." + name
		}
		p.print("(" + name + ")\n")
	case "query":
		p.print("\n")
		sql, _ := in["sql"].(string)
		lines := strings.Split(strings.TrimSpace(sql), "\n")
		const maxLines = 7
		if len(lines) > maxLines {
			lines = append(lines[:maxLines-1], "…")
		}
		for _, l := range lines {
			p.print("   " + dim + "│ " + truncate(strings.TrimRight(l, " \t"), p.width-6) + reset + "\n")
		}
	default:
		p.print("()\n")
	}
	p.pause(900 * time.Millisecond)
	if e.IsError {
		msg := strings.TrimSpace(strings.SplitN(e.Result, "\n", 2)[0])
		p.print("   " + red + "⎿ ✗ " + wrapPlain(msg, p.width-8, "       ") + reset + "\n")
	} else {
		p.print("   " + dim + "⎿ " + summarize(e) + reset + "\n")
	}
	p.pause(500 * time.Millisecond)
}

// summarize describes a successful tool result in a few words.
func summarize(e Event) string {
	switch e.Tool {
	case "list_tables":
		var r struct {
			Tables []struct {
				Type string `json:"type"`
			} `json:"tables"`
		}
		if json.Unmarshal([]byte(e.Result), &r) == nil {
			tables, views := 0, 0
			for _, t := range r.Tables {
				if strings.Contains(t.Type, "view") {
					views++
				} else {
					tables++
				}
			}
			return fmt.Sprintf("%s, %s", plural(tables, "table"), plural(views, "view"))
		}
	case "describe_table":
		var r struct {
			Columns []json.RawMessage `json:"columns"`
		}
		if json.Unmarshal([]byte(e.Result), &r) == nil {
			return plural(len(r.Columns), "column")
		}
	case "query":
		var r struct {
			RowCount  int  `json:"row_count"`
			Truncated bool `json:"truncated"`
		}
		if json.Unmarshal([]byte(e.Result), &r) == nil {
			s := plural(r.RowCount, "row")
			if r.Truncated {
				s += " (truncated)"
			}
			return s
		}
	}
	return "done"
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

func wrapPlain(s string, width int, indent string) string {
	var b strings.Builder
	col := 0
	for i, word := range strings.Fields(s) {
		wl := utf8.RuneCountInString(word)
		if i > 0 {
			if col+1+wl > width {
				b.WriteString("\n" + indent)
				col = 0
			} else {
				b.WriteString(" ")
				col++
			}
		}
		b.WriteString(word)
		col += wl
	}
	return b.String()
}

// renderMarkdown turns the small Markdown subset the system prompt allows
// (bold, inline code, bullet lists, tables) into indented, wrapped ANSI text.
func renderMarkdown(md string, width int) string {
	var out []string
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")
	var st inlineState
	for i := 0; i < len(lines); i++ {
		line := strings.TrimRight(lines[i], " ")
		if strings.HasPrefix(strings.TrimSpace(line), "|") {
			j := i
			for j < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[j]), "|") {
				j++
			}
			out = append(out, renderTable(lines[i:j])...)
			i = j - 1
			continue
		}
		indent := "  "
		trimmed := strings.TrimLeft(line, " ")
		lead := len(line) - len(trimmed)
		for _, bullet := range []string{"- ", "* "} {
			if strings.HasPrefix(trimmed, bullet) {
				trimmed = "• " + trimmed[len(bullet):]
				break
			}
		}
		prefix := indent + strings.Repeat(" ", lead)
		hanging := prefix
		if strings.HasPrefix(trimmed, "• ") {
			hanging += "  "
		}
		for k, l := range wrapMarkdown(trimmed, width-len(prefix)) {
			p := prefix
			if k > 0 {
				p = hanging
			}
			out = append(out, p+st.apply(l))
		}
	}
	return strings.Join(out, "\n") + reset + "\n"
}

// wrapMarkdown wraps on word boundaries, not counting ** and ` markers.
func wrapMarkdown(s string, width int) []string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	cur, col := "", 0
	for _, w := range words {
		wl := utf8.RuneCountInString(strings.NewReplacer("*", "", "`", "").Replace(w))
		if col > 0 && col+1+wl > width {
			lines = append(lines, cur)
			cur, col = "", 0
		}
		if col > 0 {
			cur += " "
			col++
		}
		cur += w
		col += wl
	}
	return append(lines, cur)
}

// inlineState carries bold, italic and code spans across wrapped lines.
type inlineState struct{ bold, italic, code bool }

func (st *inlineState) apply(line string) string {
	var b strings.Builder
	b.WriteString(st.style())
	for i := 0; i < len(line); i++ {
		switch {
		case strings.HasPrefix(line[i:], "**") && !st.code:
			st.bold = !st.bold
			b.WriteString(reset + st.style())
			i++
		case line[i] == '`':
			st.code = !st.code
			b.WriteString(reset + st.style())
		case line[i] == '*' && !st.code:
			st.italic = !st.italic
			b.WriteString(reset + st.style())
		default:
			b.WriteByte(line[i])
		}
	}
	b.WriteString(reset)
	return b.String()
}

func (st *inlineState) style() string {
	s := ""
	if st.bold {
		s += bold
	}
	if st.italic {
		s += italic
	}
	if st.code {
		s += yellow
	}
	return s
}

func renderTable(rows []string) []string {
	var cells [][]string
	for _, r := range rows {
		r = strings.Trim(strings.TrimSpace(r), "|")
		parts := strings.Split(r, "|")
		isRule := true
		for k, c := range parts {
			c = strings.TrimSpace(strings.NewReplacer("*", "", "`", "").Replace(c))
			parts[k] = c
			if strings.Trim(c, ":-") != "" {
				isRule = false
			}
		}
		if !isRule {
			cells = append(cells, parts)
		}
	}
	widths := map[int]int{}
	for _, r := range cells {
		for k, c := range r {
			widths[k] = max(widths[k], utf8.RuneCountInString(c))
		}
	}
	var out []string
	for n, r := range cells {
		var b strings.Builder
		b.WriteString("  ")
		for k, c := range r {
			pad := strings.Repeat(" ", widths[k]-utf8.RuneCountInString(c))
			if n == 0 {
				b.WriteString(bold + cyan + c + reset + pad + "   ")
			} else {
				b.WriteString(c + pad + "   ")
			}
		}
		out = append(out, strings.TrimRight(b.String(), " "))
	}
	return out
}

func (p *player) print(s string) {
	_, _ = io.WriteString(p.w, s)
	_ = p.w.Flush()
}

func (p *player) pause(d time.Duration) {
	if p.speed > 0 {
		time.Sleep(time.Duration(float64(d) / p.speed))
	}
}

// typeText prints s one rune at a time.
func (p *player) typeText(s string, perRune time.Duration) {
	for _, r := range s {
		p.print(string(r))
		p.pause(perRune)
	}
}

// stream prints s a few runes at a time, keeping ANSI escape sequences whole.
func (p *player) stream(s string, perRune time.Duration) {
	const chunk = 3
	var b strings.Builder
	n := 0
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			j := strings.IndexByte(s[i:], 'm')
			if j < 0 {
				j = len(s) - i - 1
			}
			b.WriteString(s[i : i+j+1])
			i += j + 1
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		b.WriteRune(r)
		i += size
		if n++; n%chunk == 0 || r == '\n' {
			p.print(b.String())
			b.Reset()
			p.pause(perRune * chunk)
		}
	}
	p.print(b.String())
}
