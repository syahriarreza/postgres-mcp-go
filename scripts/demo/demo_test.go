package main

import (
	"regexp"
	"strings"
	"testing"
)

// A trimmed `claude -p --output-format stream-json --verbose` session with
// two parallel tool calls whose results arrive in reverse order.
const sampleStream = `{"type":"system","subtype":"init","cwd":"/home/someone/private","session_id":"abc","model":"claude-test","claude_code_version":"9.9.9","mcp_servers":[{"name":"postgres","status":"connected"}]}
{"type":"assistant","message":{"content":[{"type":"thinking","thinking":"hidden"},{"type":"text","text":"Checking."}]}}
{"type":"assistant","message":{"content":[{"type":"tool_use","id":"t1","name":"mcp__postgres__query","input":{"sql":"DELETE FROM orders"}},{"type":"tool_use","id":"t2","name":"mcp__postgres__list_tables","input":{}}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t2","content":"{\"tables\":[{\"type\":\"table\"},{\"type\":\"view\"}]}"}]}}
{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":[{"type":"text","text":"query not allowed: only read-only queries starting with SELECT, WITH, VALUES or TABLE are allowed, got DELETE"}]}]}}
{"type":"assistant","message":{"content":[{"type":"text","text":"It was **rejected**."}]}}
{"type":"result","subtype":"success","is_error":false,"result":"It was **rejected**.","session_id":"abc"}
`

func TestParseStream(t *testing.T) {
	run, err := parseStream("Delete it", []byte(sampleStream))
	if err != nil {
		t.Fatal(err)
	}
	if run.model != "claude-test" || run.version != "9.9.9" {
		t.Errorf("model %q, version %q", run.model, run.version)
	}
	ev := run.scene.Events
	if len(ev) != 4 {
		t.Fatalf("got %d events, want 4: %+v", len(ev), ev)
	}
	if ev[1].Tool != "query" || !ev[1].IsError || !strings.Contains(ev[1].Result, "got DELETE") {
		t.Errorf("query event: %+v", ev[1])
	}
	if ev[2].Tool != "list_tables" || ev[2].IsError || summarize(ev[2]) != "1 table, 1 view" {
		t.Errorf("list_tables event: %+v, summary %q", ev[2], summarize(ev[2]))
	}
	if got := finalAnswer(run.scene); got != "It was **rejected**." {
		t.Errorf("final answer %q", got)
	}
	if err := rejectedQuery("only read-only queries")(run.scene); err != nil {
		t.Error(err)
	}
	if err := succeededQuery()(run.scene); err == nil {
		t.Error("succeededQuery accepted a scene whose only query failed")
	}
}

func TestParseStreamFailures(t *testing.T) {
	for name, stream := range map[string]string{
		"server down": `{"type":"system","subtype":"init","mcp_servers":[{"name":"postgres","status":"failed"}]}`,
		"api error":   `{"type":"result","subtype":"success","is_error":true,"result":"session limit"}`,
		"no result":   `{"type":"assistant","message":{"content":[{"type":"text","text":"hi"}]}}`,
	} {
		if _, err := parseStream("q", []byte(stream)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

var ansi = regexp.MustCompile("\x1b\\[[0-9;?]*[a-zA-Z]")

func TestRenderMarkdown(t *testing.T) {
	md := "**Top customers:**\n\n| Rank | Customer |\n|---|---|\n| 1 | Emeka Obi |\n\n- a `code` span and a long line that has to wrap somewhere"
	got := ansi.ReplaceAllString(renderMarkdown(md, 40), "")
	want := strings.Join([]string{
		"  Top customers:",
		"  ",
		"  Rank   Customer",
		"  1      Emeka Obi",
		"  ",
		"  • a code span and a long line that has",
		"    to wrap somewhere",
		"",
	}, "\n")
	if got != want {
		t.Errorf("renderMarkdown:\n%q\nwant\n%q", got, want)
	}
}
