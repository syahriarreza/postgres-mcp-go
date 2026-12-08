// Command demo produces the README demo GIF in two steps.
//
//	go run ./scripts/demo capture -server bin/postgres-mcp-go -database-url ... -out docs/demo-transcript.json
//	go run ./scripts/demo replay docs/demo-transcript.json
//
// capture asks the questions of docs/demo.md to a real Claude Code session
// (`claude -p`) connected to the server over stdio and saves a sanitized
// transcript: prompts, tool calls, tool results and answers, without paths,
// session IDs or credentials. replay prints that transcript with typing and
// streaming delays; docs/demo.tape records the replay with VHS. Splitting the
// two keeps Claude credentials on the host and makes the GIF reproducible
// without calling the model again. scripts/demo/record.sh runs everything.
package main

import (
	"fmt"
	"os"
)

// Transcript is the file written by capture and read by replay.
type Transcript struct {
	Recorded          string  `json:"recorded"`
	ClaudeCodeVersion string  `json:"claude_code_version"`
	Model             string  `json:"model"`
	Scenes            []Scene `json:"scenes"`
}

// Scene is one `claude -p` run.
type Scene struct {
	Prompt string `json:"prompt"`
	// Attempts is how many runs it took to meet the scene's expectation; a
	// model sometimes answers a write request without calling the tool.
	Attempts int     `json:"attempts"`
	Events   []Event `json:"events"`
}

// Event is one step of a scene, in the order Claude produced it: a text
// block, or a tool call together with its result.
type Event struct {
	Kind    string `json:"kind"` // "text" or "tool"
	Text    string `json:"text,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Input   string `json:"input,omitempty"` // tool call arguments as JSON
	Result  string `json:"result,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "capture":
		err = runCapture(os.Args[2:])
	case "replay":
		err = runReplay(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "demo:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: demo capture [flags] | demo replay [flags] <transcript.json>")
	os.Exit(2)
}
