package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------- calculator

func TestEvaluate(t *testing.T) {
	cases := map[string]float64{
		"2340*0.15":     351,
		"1 + 2 * 3":     7,
		"(1 + 2) * 3":   9,
		"2^3^2":         512, // right-associative: 2^(3^2)
		"-3 + 5":        2,
		"10 / 4":        2.5,
		"3,5 * 2":       7, // Brazilian decimal comma
		"  ((4))  ":     4,
		"2 x 3":         6,
		"-(2 + 3) * -2": 10,
	}
	for in, want := range cases {
		got, err := Evaluate(in)
		if err != nil {
			t.Errorf("Evaluate(%q) error: %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("Evaluate(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestEvaluateRejectsBadInput(t *testing.T) {
	for _, in := range []string{"", "1/0", "2 +", "(1 + 2", "os.exit(1)", "1; rm -rf /", strings.Repeat("(", 500) + "1"} {
		if _, err := Evaluate(in); err == nil {
			t.Errorf("Evaluate(%q) should fail", in)
		}
	}
}

// ---------------------------------------------------------------- read_file sandbox

func TestReadFileStaysInsideWorkspace(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(filepath.Dir(root), "secret.txt")
	_ = os.WriteFile(secret, []byte("top secret"), 0o600)
	defer os.Remove(secret)

	tool := ReadFileTool{Root: root}
	ctx := context.Background()

	got, err := tool.Run(ctx, json.RawMessage(`{"path":"notes.txt"}`))
	if err != nil || got != "hello" {
		t.Fatalf("reading notes.txt: got %q, err %v", got, err)
	}

	list, err := tool.Run(ctx, json.RawMessage(`{"path":""}`))
	if err != nil || !strings.Contains(list, "notes.txt") {
		t.Fatalf("listing: got %q, err %v", list, err)
	}

	attacks := []string{"../secret.txt", `..\\secret.txt`, "sub/../../secret.txt", filepath.ToSlash(secret)}
	for _, p := range attacks {
		args, _ := json.Marshal(map[string]string{"path": p})
		if out, err := tool.Run(ctx, args); err == nil {
			t.Errorf("path %q should be denied, got %q", p, out)
		}
	}
}

// ---------------------------------------------------------------- CEP tool

func TestCEPTool(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/01001000") {
			w.Write([]byte(`{"cep":"01001000","state":"SP","city":"São Paulo","neighborhood":"Sé","street":"Praça da Sé"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	tool := CEPTool{BaseURL: srv.URL + "/"}
	ctx := context.Background()

	got, err := tool.Run(ctx, json.RawMessage(`{"cep":"01001-000"}`))
	if err != nil || !strings.Contains(got, "Praça da Sé") {
		t.Fatalf("got %q, err %v", got, err)
	}
	if got, _ := tool.Run(ctx, json.RawMessage(`{"cep":"99999999"}`)); got != "CEP not found." {
		t.Errorf("unknown CEP: got %q", got)
	}
	if _, err := tool.Run(ctx, json.RawMessage(`{"cep":"123"}`)); err == nil {
		t.Error("short CEP should be rejected before calling the API")
	}
}

func TestDateTimeTool(t *testing.T) {
	fixed := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	got, err := DateTimeTool{Now: func() time.Time { return fixed }}.Run(context.Background(), nil)
	if err != nil || !strings.Contains(got, "2026-12-15 09:00") {
		t.Fatalf("got %q, err %v", got, err)
	}
}

// ---------------------------------------------------------------- the agent loop

// fakeModel replays scripted replies, so the loop can be tested without any real AI.
type fakeModel struct {
	replies []Message
	calls   int
	seen    [][]Message
}

func (f *fakeModel) Chat(_ context.Context, msgs []Message, _ []ToolSpec) (Message, error) {
	f.seen = append(f.seen, append([]Message(nil), msgs...))
	r := f.replies[f.calls]
	f.calls++
	return r, nil
}

func toolCall(name, args string) ToolCall {
	var c ToolCall
	c.Function.Name = name
	c.Function.Arguments = json.RawMessage(args)
	return c
}

func TestAgentRunsToolsThenAnswers(t *testing.T) {
	model := &fakeModel{replies: []Message{
		{Role: "assistant", ToolCalls: []ToolCall{toolCall("calculator", `{"expression":"2340*0.15"}`)}},
		{Role: "assistant", Content: "15% de 2.340 é 351."},
	}}
	agent := NewAgent(model, []Tool{CalculatorTool{}}, 5)

	var steps []Step
	agent.OnStep = func(s Step) { steps = append(steps, s) }

	answer, err := agent.Ask(context.Background(), "quanto é 15% de 2340?")
	if err != nil {
		t.Fatal(err)
	}
	if answer != "15% de 2.340 é 351." {
		t.Errorf("answer = %q", answer)
	}
	if model.calls != 2 {
		t.Errorf("model called %d times, want 2", model.calls)
	}
	// The second call must include the tool result, otherwise the model never sees it.
	last := model.seen[1][len(model.seen[1])-1]
	if last.Role != "tool" || last.Content != "351" || last.ToolName != "calculator" {
		t.Errorf("tool result not sent back correctly: %+v", last)
	}
	if len(steps) != 2 || steps[0].Kind != "tool_call" || steps[1].Kind != "tool_result" {
		t.Errorf("unexpected steps: %+v", steps)
	}
}

func TestAgentReportsToolErrorsToModel(t *testing.T) {
	model := &fakeModel{replies: []Message{
		{Role: "assistant", ToolCalls: []ToolCall{toolCall("does_not_exist", `{}`)}},
		{Role: "assistant", Content: "Não consegui usar essa ferramenta."},
	}}
	agent := NewAgent(model, []Tool{CalculatorTool{}}, 5)
	if _, err := agent.Ask(context.Background(), "oi"); err != nil {
		t.Fatal(err)
	}
	last := model.seen[1][len(model.seen[1])-1]
	if !strings.HasPrefix(last.Content, "ERROR:") {
		t.Errorf("model should receive the error, got %q", last.Content)
	}
}

func TestAgentStopsAtMaxSteps(t *testing.T) {
	loop := Message{Role: "assistant", ToolCalls: []ToolCall{toolCall("calculator", `{"expression":"1+1"}`)}}
	model := &fakeModel{replies: []Message{loop, loop, loop, loop}}
	agent := NewAgent(model, []Tool{CalculatorTool{}}, 3)
	if _, err := agent.Ask(context.Background(), "loop forever"); err == nil {
		t.Fatal("expected an error after hitting the step limit")
	}
	if model.calls != 3 {
		t.Errorf("model called %d times, want 3", model.calls)
	}
}
