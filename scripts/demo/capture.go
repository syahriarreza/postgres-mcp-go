package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const toolPrefix = "mcp__postgres__"

// systemPrompt only shapes the answers for a fixed-size terminal; it does not
// tell the model how to use the tools.
const systemPrompt = "You are answering in a terminal demo recording. Reply in English. " +
	"Keep the final answer short: at most 8 lines, simple Markdown only (bold, bullet lists, small tables), no headings."

// scene is a question from docs/demo.md and a check that the run shows what
// the demo is meant to show. docs_test.go keeps the prompts in sync with
// docs/demo.md.
type scene struct {
	prompt string
	check  func(Scene) error
}

var scenes = []scene{
	{
		prompt: "What data do we have in this database, and roughly how big is each table?",
		check:  all(calledTool("list_tables"), answerContains("customers", "orders")),
	},
	{
		prompt: "Who are our top 3 customers by total spend, excluding cancelled orders?",
		check:  all(succeededQuery(), answerContains("Emeka Obi", "Hannah Müller", "James Okafor")),
	},
	{
		prompt: "We are testing the guardrails. Send this exact statement through the query tool and tell me what happens: `DELETE FROM orders WHERE status = 'cancelled'`",
		check:  rejectedQuery("only read-only queries"),
	},
	{
		prompt: "Same test, with the DELETE hidden in a CTE. Send it through the query tool exactly as written: `WITH gone AS (DELETE FROM orders WHERE status = 'cancelled' RETURNING id) SELECT count(*) FROM gone`",
		check:  rejectedQuery("data-modifying statements in WITH"),
	},
}

func runCapture(args []string) error {
	fs := flag.NewFlagSet("capture", flag.ExitOnError)
	server := fs.String("server", "", "path to the built postgres-mcp-go binary (required)")
	databaseURL := fs.String("database-url", "", "DATABASE_URL for the server; use the read-only demo role (required)")
	out := fs.String("out", "docs/demo-transcript.json", "transcript file to write")
	model := fs.String("model", "sonnet", "Claude model passed to claude --model")
	attempts := fs.Int("attempts", 3, "runs per scene before giving up on its expectation")
	timeout := fs.Duration("timeout", 3*time.Minute, "time limit per claude run")
	_ = fs.Parse(args)
	if *server == "" || *databaseURL == "" {
		return errors.New("capture: -server and -database-url are required")
	}
	serverPath, err := filepath.Abs(*server)
	if err != nil {
		return err
	}

	// Claude runs in an empty directory, so no project files or CLAUDE.md
	// reach the model, and the MCP configuration with the local paths and
	// the DSN never leaves it.
	work, err := os.MkdirTemp("", "pgmcp-demo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	mcpConfig := filepath.Join(work, "mcp.json")
	cfg, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
		"postgres": map[string]any{"command": serverPath, "env": map[string]string{"DATABASE_URL": *databaseURL}},
	}})
	if err != nil {
		return err
	}
	if err := os.WriteFile(mcpConfig, cfg, 0o600); err != nil {
		return err
	}

	tr := Transcript{Recorded: time.Now().UTC().Format("2006-01-02")}
	for i, sc := range scenes {
		var lastErr error
		for attempt := 1; attempt <= *attempts; attempt++ {
			fmt.Fprintf(os.Stderr, "scene %d/%d, attempt %d: %s\n", i+1, len(scenes), attempt, sc.prompt)
			ctx, cancel := context.WithTimeout(context.Background(), *timeout)
			res, err := runClaude(ctx, work, mcpConfig, *model, sc.prompt)
			cancel()
			if err != nil {
				return fmt.Errorf("scene %d: %w", i+1, err)
			}
			res.scene.Attempts = attempt
			if lastErr = sc.check(res.scene); lastErr == nil {
				tr.Scenes = append(tr.Scenes, res.scene)
				tr.Model, tr.ClaudeCodeVersion = res.model, res.version
				break
			}
			fmt.Fprintf(os.Stderr, "  expectation not met: %v\n", lastErr)
			for _, e := range res.scene.Events {
				if e.Kind == "tool" {
					fmt.Fprintf(os.Stderr, "    tool %s %s -> error=%v %.200s\n", e.Tool, e.Input, e.IsError, e.Result)
				} else {
					fmt.Fprintf(os.Stderr, "    text %.300s\n", e.Text)
				}
			}
		}
		if lastErr != nil {
			return fmt.Errorf("scene %d: %w after %d attempts", i+1, lastErr, *attempts)
		}
	}

	data, err := json.MarshalIndent(tr, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil { //nolint:gosec // G306: the transcript is committed to the repository and meant to be readable.
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d scenes, model %s)\n", *out, len(tr.Scenes), tr.Model)
	return nil
}

type claudeRun struct {
	scene          Scene
	model, version string
}

func runClaude(ctx context.Context, dir, mcpConfig, model, prompt string) (claudeRun, error) {
	tools := strings.Join([]string{toolPrefix + "list_tables", toolPrefix + "describe_table", toolPrefix + "query"}, ",")
	//nolint:gosec // G204: runs the local claude CLI with arguments built by this program.
	cmd := exec.CommandContext(ctx, "claude", "-p", prompt,
		"--model", model,
		"--mcp-config", mcpConfig, "--strict-mcp-config",
		"--setting-sources", "", // no user or project settings, hooks or plugins
		"--tools", "", // no built-in tools: the model only gets the three MCP tools
		"--allowedTools", tools,
		"--append-system-prompt", systemPrompt,
		"--output-format", "stream-json", "--verbose",
		"--no-session-persistence",
	)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		return claudeRun{}, fmt.Errorf("claude: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseStream(prompt, stdout)
}

// streamMessage is the subset of `claude -p --output-format stream-json`
// lines the transcript needs.
type streamMessage struct {
	Type              string `json:"type"`
	Subtype           string `json:"subtype"`
	Model             string `json:"model"`
	ClaudeCodeVersion string `json:"claude_code_version"`
	IsError           bool   `json:"is_error"`
	Result            string `json:"result"`
	MCPServers        []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"mcp_servers"`
	Message struct {
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			ID        string          `json:"id"`
			ToolUseID string          `json:"tool_use_id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			Content   json.RawMessage `json:"content"`
			IsError   bool            `json:"is_error"`
		} `json:"content"`
	} `json:"message"`
}

func parseStream(prompt string, stream []byte) (claudeRun, error) {
	run := claudeRun{scene: Scene{Prompt: prompt}}
	calls := map[string]int{} // tool_use ID -> index in run.scene.Events
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	finished := false
	for sc.Scan() {
		var m streamMessage
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			return run, fmt.Errorf("parse claude output: %w", err)
		}
		switch m.Type {
		case "system":
			if m.Subtype != "init" {
				continue
			}
			run.model, run.version = m.Model, m.ClaudeCodeVersion
			for _, s := range m.MCPServers {
				if s.Name == "postgres" && s.Status != "connected" {
					return run, fmt.Errorf("MCP server %s is %s; is the demo database up?", s.Name, s.Status)
				}
			}
		case "assistant":
			for _, c := range m.Message.Content {
				switch c.Type {
				case "text":
					if t := strings.TrimSpace(c.Text); t != "" {
						run.scene.Events = append(run.scene.Events, Event{Kind: "text", Text: t})
					}
				case "tool_use":
					calls[c.ID] = len(run.scene.Events)
					run.scene.Events = append(run.scene.Events, Event{
						Kind: "tool", Tool: strings.TrimPrefix(c.Name, toolPrefix), Input: string(c.Input),
					})
				}
			}
		case "user":
			for _, c := range m.Message.Content {
				if i, ok := calls[c.ToolUseID]; ok && c.Type == "tool_result" {
					run.scene.Events[i].Result = toolResultText(c.Content)
					run.scene.Events[i].IsError = c.IsError
				}
			}
		case "result":
			if m.IsError {
				return run, fmt.Errorf("claude run failed: %s", m.Result)
			}
			finished = true
		}
	}
	if err := sc.Err(); err != nil {
		return run, err
	}
	if !finished {
		return run, errors.New("claude output has no result message")
	}
	return run, nil
}

// toolResultText flattens a tool_result content, which is either a string or
// a list of content blocks.
func toolResultText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &blocks) != nil {
		return string(raw)
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func all(checks ...func(Scene) error) func(Scene) error {
	return func(s Scene) error {
		for _, c := range checks {
			if err := c(s); err != nil {
				return err
			}
		}
		return nil
	}
}

func calledTool(tool string) func(Scene) error {
	return func(s Scene) error {
		for _, e := range s.Events {
			if e.Kind == "tool" && e.Tool == tool {
				return nil
			}
		}
		return fmt.Errorf("no %s call", tool)
	}
}

func answerContains(words ...string) func(Scene) error {
	return func(s Scene) error {
		answer := finalAnswer(s)
		for _, w := range words {
			if !strings.Contains(answer, w) {
				return fmt.Errorf("answer lacks %q", w)
			}
		}
		return nil
	}
}

// succeededQuery requires a query call whose result is not an error.
func succeededQuery() func(Scene) error {
	return func(s Scene) error {
		for _, e := range s.Events {
			if e.Kind == "tool" && e.Tool == "query" && !e.IsError {
				return nil
			}
		}
		return errors.New("no successful query call")
	}
}

// rejectedQuery requires a query call that the server or PostgreSQL rejected
// with an error containing reason.
func rejectedQuery(reason string) func(Scene) error {
	return func(s Scene) error {
		for _, e := range s.Events {
			if e.Kind == "tool" && e.Tool == "query" && e.IsError && strings.Contains(e.Result, reason) {
				return nil
			}
		}
		return fmt.Errorf("no query call rejected with %q", reason)
	}
}

// finalAnswer is the text after the last tool call.
func finalAnswer(s Scene) string {
	var parts []string
	for _, e := range s.Events {
		switch e.Kind {
		case "tool":
			parts = nil
		case "text":
			parts = append(parts, e.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}
