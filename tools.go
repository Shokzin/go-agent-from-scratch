package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Tool is something the model can ask the agent to run.
// The model never runs code itself: it only says "call X with these arguments",
// and the agent decides whether and how to do it.
type Tool interface {
	Spec() ToolSpec
	Run(ctx context.Context, args json.RawMessage) (string, error)
}

func spec(name, description string, params map[string]any) ToolSpec {
	return ToolSpec{Type: "function", Function: FunctionSpec{Name: name, Description: description, Parameters: params}}
}

func object(props map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func str(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

// ---------------------------------------------------------------- calculator

// CalculatorTool evaluates arithmetic with its own small parser (no eval, no shell).
type CalculatorTool struct{}

func (CalculatorTool) Spec() ToolSpec {
	return spec("calculator",
		"Evaluates an arithmetic expression exactly. Supports + - * / ^ and parentheses. "+
			"Use it for ANY calculation instead of doing math in your head. "+
			"Percentages must be written as multiplication, e.g. 15% of 2340 -> 2340*0.15.",
		object(map[string]any{"expression": str("The expression, e.g. (2340*0.15)+10")}, "expression"))
}

func (CalculatorTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Expression string `json:"expression"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	v, err := Evaluate(in.Expression)
	if err != nil {
		return "", err
	}
	return strconv.FormatFloat(v, 'f', -1, 64), nil
}

// ---------------------------------------------------------------- CEP lookup

// CEPTool looks up a Brazilian postal code (CEP) on the free public BrasilAPI.
type CEPTool struct {
	BaseURL string // defaults to BrasilAPI; tests point it at a fake server
	HTTP    *http.Client
}

var cepDigits = regexp.MustCompile(`^\d{8}$`)

func (CEPTool) Spec() ToolSpec {
	return spec("lookup_cep",
		"Looks up a Brazilian postal code (CEP) and returns street, neighbourhood, city and state. "+
			"Never guess an address: always use this tool.",
		object(map[string]any{"cep": str("The CEP, with or without the dash, e.g. 01001-000")}, "cep"))
}

func (t CEPTool) Run(ctx context.Context, args json.RawMessage) (string, error) {
	var in struct {
		CEP string `json:"cep"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	cep := strings.NewReplacer("-", "", ".", "", " ", "").Replace(in.CEP)
	if !cepDigits.MatchString(cep) {
		return "", fmt.Errorf("invalid CEP %q: it must have 8 digits", in.CEP)
	}

	base := t.BaseURL
	if base == "" {
		base = "https://brasilapi.com.br/api/cep/v1/"
	}
	client := t.HTTP
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+cep, nil)
	if err != nil {
		return "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("CEP service unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "CEP not found.", nil
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("CEP service returned %s", resp.Status)
	}

	var out struct {
		CEP          string `json:"cep"`
		State        string `json:"state"`
		City         string `json:"city"`
		Neighborhood string `json:"neighborhood"`
		Street       string `json:"street"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("could not read CEP response: %w", err)
	}
	return fmt.Sprintf("CEP %s: %s, %s, %s - %s", out.CEP, out.Street, out.Neighborhood, out.City, out.State), nil
}

// ---------------------------------------------------------------- date and time

// DateTimeTool tells the model the current date and time, which it cannot know on its own.
type DateTimeTool struct {
	Now func() time.Time // injectable for tests
}

func (DateTimeTool) Spec() ToolSpec {
	return spec("current_datetime",
		"Returns the current date, time and weekday in Brasília time (America/Sao_Paulo). "+
			"Use it whenever the answer depends on today's date.",
		object(map[string]any{}))
}

func (t DateTimeTool) Run(_ context.Context, _ json.RawMessage) (string, error) {
	now := time.Now
	if t.Now != nil {
		now = t.Now
	}
	loc, err := time.LoadLocation("America/Sao_Paulo")
	if err != nil {
		loc = time.FixedZone("BRT", -3*60*60)
	}
	return now().In(loc).Format("Monday, 2006-01-02 15:04 (MST)"), nil
}

// ---------------------------------------------------------------- read file (sandboxed)

// ReadFileTool lets the model read text files, but ONLY inside one folder (the workspace).
// Anything the model sends is treated as untrusted input: "../" tricks and absolute paths are refused.
type ReadFileTool struct {
	Root     string
	MaxBytes int64
}

func (ReadFileTool) Spec() ToolSpec {
	return spec("read_file",
		"Reads a text file from the workspace folder. Use list mode by passing an empty path to see which files exist.",
		object(map[string]any{"path": str("File name relative to the workspace, e.g. notes.txt. Empty string lists the files.")}, "path"))
}

func (t ReadFileTool) Run(_ context.Context, args json.RawMessage) (string, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}

	root, err := filepath.Abs(t.Root)
	if err != nil {
		return "", err
	}

	if strings.TrimSpace(in.Path) == "" {
		entries, err := os.ReadDir(root)
		if err != nil {
			return "", fmt.Errorf("could not list workspace: %w", err)
		}
		var names []string
		for _, e := range entries {
			if !e.IsDir() {
				names = append(names, e.Name())
			}
		}
		if len(names) == 0 {
			return "The workspace is empty.", nil
		}
		return "Files: " + strings.Join(names, ", "), nil
	}

	full, err := safeJoin(root, in.Path)
	if err != nil {
		return "", err
	}

	f, err := os.Open(full)
	if err != nil {
		return "", fmt.Errorf("could not open %q", in.Path)
	}
	defer f.Close()

	limit := t.MaxBytes
	if limit <= 0 {
		limit = 20_000
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(data)) > limit {
		return string(data[:limit]) + "\n[...file truncated...]", nil
	}
	return string(data), nil
}

// safeJoin resolves name inside root and refuses anything that would escape it.
func safeJoin(root, name string) (string, error) {
	if filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return "", fmt.Errorf("access denied: absolute paths are not allowed")
	}
	full := filepath.Join(root, name)
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("access denied: %q is outside the workspace", name)
	}
	// Also follow symlinks, so a link inside the workspace cannot point outside it.
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		realRoot, _ := filepath.EvalSymlinks(root)
		rel, err := filepath.Rel(realRoot, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("access denied: %q points outside the workspace", name)
		}
	}
	return full, nil
}
