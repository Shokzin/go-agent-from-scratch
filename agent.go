package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Step is one thing that happened inside the loop. The UI prints these so you can
// watch the agent "think → act → observe".
type Step struct {
	Kind   string // "tool_call", "tool_result", "tool_error"
	Tool   string
	Detail string
}

// Agent is the whole idea of an AI agent in one struct:
// a model, a set of tools, and a loop that keeps going until the model stops asking for tools.
type Agent struct {
	Model    ChatModel
	Tools    map[string]Tool
	MaxSteps int        // safety limit: an agent must never loop forever
	OnStep   func(Step) // optional, for printing progress
	history  []Message
}

const systemPrompt = `You are a helpful assistant that runs on the user's own computer.
You can call tools. Rules:
- Use the calculator for every calculation, even simple ones.
- Use lookup_cep for any Brazilian postal code. Never guess addresses.
- Use current_datetime whenever the answer depends on today's date.
- Use read_file to read files the user mentions; pass an empty path to list them.
- If a tool fails, say so honestly instead of inventing a result.
- Answer in the same language the user wrote in, briefly.`

func NewAgent(model ChatModel, tools []Tool, maxSteps int) *Agent {
	m := make(map[string]Tool, len(tools))
	for _, t := range tools {
		m[t.Spec().Function.Name] = t
	}
	return &Agent{
		Model:    model,
		Tools:    m,
		MaxSteps: maxSteps,
		history:  []Message{{Role: "system", Content: systemPrompt}},
	}
}

func (a *Agent) specs() []ToolSpec {
	out := make([]ToolSpec, 0, len(a.Tools))
	for _, t := range a.Tools {
		out = append(out, t.Spec())
	}
	return out
}

func (a *Agent) emit(s Step) {
	if a.OnStep != nil {
		a.OnStep(s)
	}
}

// Ask runs the agent loop for one user message and returns the final answer.
//
//  1. send the conversation + tool descriptions to the model
//  2. if the model asks for tools, run them and add the results to the conversation
//  3. repeat until the model answers without asking for tools (or the step limit is hit)
func (a *Agent) Ask(ctx context.Context, userInput string) (string, error) {
	a.history = append(a.history, Message{Role: "user", Content: userInput})
	tools := a.specs()

	for step := 0; step < a.MaxSteps; step++ {
		reply, err := a.Model.Chat(ctx, a.history, tools)
		if err != nil {
			return "", err
		}
		a.history = append(a.history, reply)

		if len(reply.ToolCalls) == 0 {
			return strings.TrimSpace(reply.Content), nil
		}

		for _, call := range reply.ToolCalls {
			name := call.Function.Name
			args := call.Function.Arguments
			if len(args) == 0 {
				args = json.RawMessage(`{}`)
			}
			a.emit(Step{Kind: "tool_call", Tool: name, Detail: string(args)})

			result, err := a.runTool(ctx, name, args)
			if err != nil {
				// The error goes back to the model as text, so it can recover or explain.
				result = "ERROR: " + err.Error()
				a.emit(Step{Kind: "tool_error", Tool: name, Detail: err.Error()})
			} else {
				a.emit(Step{Kind: "tool_result", Tool: name, Detail: result})
			}
			a.history = append(a.history, Message{Role: "tool", ToolName: name, Content: result})
		}
	}
	return "", fmt.Errorf("stopped after %d steps without a final answer", a.MaxSteps)
}

func (a *Agent) runTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	tool, ok := a.Tools[name]
	if !ok {
		return "", fmt.Errorf("unknown tool %q", name)
	}
	return tool.Run(ctx, args)
}

// Reset clears the conversation but keeps the system prompt.
func (a *Agent) Reset() {
	a.history = a.history[:1]
}
