// Package postgresmcpgo_test keeps the documentation honest: the README must
// describe every setting the code reads, with the defaults the code uses, and
// every JSON snippet must be valid.
package postgresmcpgo_test

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/syahriarreza/postgres-mcp-go/internal/config"
)

var envName = regexp.MustCompile(`^(DATABASE_URL|PGMCP_[A-Z0-9_]+)$`)

// envVarsInCode returns the environment variable names that appear as string
// literals in the non-test Go code, plus those interpolated in
// docker-compose.yml.
func envVarsInCode(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	fset := token.NewFileSet()
	for _, dir := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if v, err := strconv.Unquote(lit.Value); err == nil && envName.MatchString(v) {
						seen[v] = true
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	compose := readFile(t, "docker-compose.yml")
	for _, m := range regexp.MustCompile(`\$\{([A-Z0-9_]+)`).FindAllStringSubmatch(compose, -1) {
		seen[m[1]] = true
	}

	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// readmeTableRows maps each variable documented in a README table to its row.
func readmeTableRows(t *testing.T) map[string]string {
	t.Helper()
	rows := map[string]string{}
	row := regexp.MustCompile("^\\| `([A-Z0-9_]+)` \\|")
	for _, line := range strings.Split(readFile(t, "README.md"), "\n") {
		if m := row.FindStringSubmatch(line); m != nil {
			rows[m[1]] = line
		}
	}
	return rows
}

func TestReadmeDocumentsEveryEnvVar(t *testing.T) {
	inCode := envVarsInCode(t)
	if len(inCode) < 8 {
		t.Fatalf("found only %d environment variables in the code: %v", len(inCode), inCode)
	}
	documented := readmeTableRows(t)
	envExample := readFile(t, ".env.example")

	for _, name := range inCode {
		if _, ok := documented[name]; !ok {
			t.Errorf("%s is read by the code but missing from the README configuration tables", name)
		}
		if !strings.Contains(envExample, name+"=") {
			t.Errorf("%s is read by the code but missing from .env.example", name)
		}
	}
	for name := range documented {
		if !slices.Contains(inCode, name) {
			t.Errorf("%s is documented in the README but not read by the code", name)
		}
	}
	t.Logf("checked %d variables: %v", len(inCode), inCode)
}

func TestReadmeDefaultsMatchCode(t *testing.T) {
	rows := readmeTableRows(t)
	defaults := map[string]string{
		config.EnvAllowedSchemas:   strings.Join(config.DefaultAllowedSchemas, ","),
		config.EnvMaxRows:          strconv.Itoa(config.DefaultMaxRows),
		config.EnvStatementTimeout: config.DefaultStatementTimeout.String(),
		config.EnvTransport:        config.DefaultTransport,
		config.EnvHTTPAddr:         config.DefaultHTTPAddr,
		// Safe by default: the opt-outs are off unless set.
		config.EnvInsecureNoAuth:      "false",
		config.EnvAllowPrivilegedRole: "false",
	}
	for name, want := range defaults {
		cells := strings.Split(rows[name], "|")
		if len(cells) < 3 || strings.TrimSpace(cells[2]) != "`"+want+"`" {
			t.Errorf("README default for %s: row %q, want default `%s`", name, rows[name], want)
		}
	}
	if !strings.Contains(rows[config.EnvAuthToken], strconv.Itoa(config.MinAuthTokenLength)+" characters") {
		t.Errorf("README row for %s should state the minimum length %d", config.EnvAuthToken, config.MinAuthTokenLength)
	}
}

func TestReadmeHasRequiredSections(t *testing.T) {
	readme := readFile(t, "README.md")
	for _, heading := range []string{
		"## Why", "## What it does", "## Security model", "## Quickstart",
		"### Claude Desktop", "### Claude Code", "## Configuration", "## Development",
	} {
		if !strings.Contains(readme, "\n"+heading+"\n") {
			t.Errorf("README lacks the %q section", heading)
		}
	}
	if !strings.Contains(readme, "docker compose --profile app up -d --wait") || !strings.Contains(readme, "claude mcp add") {
		t.Error("README lacks the docker compose quickstart or the claude mcp add command")
	}
}

func TestMarkdownJSONSnippetsAreValid(t *testing.T) {
	files := []string{"README.md"}
	docs, err := filepath.Glob(filepath.Join("docs", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, docs...)

	block := regexp.MustCompile("(?s)```json\\n(.*?)```")
	total := 0
	for _, file := range files {
		for i, m := range block.FindAllStringSubmatch(readFile(t, file), -1) {
			total++
			if !json.Valid([]byte(m[1])) {
				t.Errorf("%s: JSON snippet #%d is invalid:\n%s", file, i+1, m[1])
			}
		}
	}
	if total == 0 {
		t.Fatal("no JSON snippets found; the Claude Desktop configuration should be one")
	}
	t.Logf("validated %d JSON snippets", total)
}

// TestDemoGIF keeps the README demo honest: the GIF is shown near the top of
// the README, stays small, and replays a transcript whose questions are the
// ones docs/demo.md asks, including a rejected write.
func TestDemoGIF(t *testing.T) {
	info, err := os.Stat(filepath.Join("docs", "demo.gif"))
	if err != nil {
		t.Fatal(err)
	}
	const limit = 5 << 20
	if info.Size() > limit {
		t.Errorf("docs/demo.gif is %d bytes, more than %d", info.Size(), limit)
	}

	readme := readFile(t, "README.md")
	gif := strings.Index(readme, "](docs/demo.gif)")
	if gif < 0 || gif > strings.Index(readme, "\n## Why\n") {
		t.Error("README should show docs/demo.gif before the Why section")
	}

	var transcript struct {
		Scenes []struct {
			Prompt string `json:"prompt"`
			Events []struct {
				Tool    string `json:"tool"`
				IsError bool   `json:"is_error"`
			} `json:"events"`
		} `json:"scenes"`
	}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join("docs", "demo-transcript.json"))), &transcript); err != nil {
		t.Fatal(err)
	}
	if len(transcript.Scenes) < 3 {
		t.Errorf("the demo transcript has %d scenes, want at least 3", len(transcript.Scenes))
	}
	demo := readFile(t, filepath.Join("docs", "demo.md"))
	rejected := false
	for _, s := range transcript.Scenes {
		if !strings.Contains(demo, "\n> "+s.Prompt+"\n") {
			t.Errorf("transcript prompt is not a question in docs/demo.md: %q", s.Prompt)
		}
		for _, e := range s.Events {
			rejected = rejected || (e.Tool == "query" && e.IsError)
		}
	}
	if !rejected {
		t.Error("the demo transcript has no rejected query")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}
