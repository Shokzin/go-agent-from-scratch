# go-agent-from-scratch

An AI agent built from scratch in Go, with **no framework and no SDK**: just the standard library, plain HTTP calls to a local model (Ollama) and a loop. It runs 100% on your own computer, for free.

The goal was to understand what an "AI agent" really is underneath the buzzword. The short answer: **a model + tools + a loop**.

> 🇧🇷 Um agente de IA feito do zero em Go, sem framework, rodando um modelo local (Ollama) no meu PC. A IA decide sozinha quando usar ferramentas (calculadora, consulta de CEP, data/hora, leitura de arquivos), e o projeto mostra cada passo desse ciclo.

<!-- Demo: add the GIF here -->
<!-- ![demo](docs/demo.gif) -->

```text
you › Quanto é 15% de 2.340 e qual o endereço do CEP 01001-000?
  🔧 calculator({"expression":"(2340*0.15)"})
     ↳ 351
  🔧 lookup_cep({"cep":"01001-000"})
     ↳ CEP 01001000: Praça da Sé, Sé, São Paulo - SP
agent › 15% de 2.340 é 351. O endereço do CEP 01001-000 é Praça da Sé, Sé, São Paulo - SP.
```

## How it works

```mermaid
flowchart TD
    U[User question] --> M[Model receives conversation + tool descriptions]
    M -->|asks for a tool| T[Agent runs the tool]
    T -->|result goes back into the conversation| M
    M -->|answers without asking for tools| A[Final answer]
    M -.->|step limit reached| S[Stop with an error]
```

1. The agent sends the conversation **plus a description of each tool** (name, what it does, its arguments as JSON Schema) to the model.
2. The model either answers, or replies with **tool calls**: "run `calculator` with `{"expression": "2340*0.15"}`".
3. The agent runs the tool **itself** and appends the result to the conversation as a `tool` message.
4. Back to step 1, until the model answers without asking for tools or the step limit is reached.

The model never executes anything. It only *asks*. The agent decides what actually runs.

## Tools

| Tool | What it does | Notes |
| --- | --- | --- |
| `calculator` | Exact arithmetic (`+ - * / ^`, parentheses) | Hand-written recursive-descent parser, no `eval` |
| `lookup_cep` | Brazilian postal code → address | Free public [BrasilAPI](https://brasilapi.com.br), input validated before the request |
| `current_datetime` | Today's date, time and weekday (Brasília time) | Models don't know what day it is |
| `read_file` | Reads text files from the `workspace/` folder only | Sandboxed, see below |

Adding a tool = implementing a two-method interface:

```go
type Tool interface {
    Spec() ToolSpec                                              // what the model sees
    Run(ctx context.Context, args json.RawMessage) (string, error) // what actually happens
}
```

## Design decisions

- **No framework.** Frameworks like LangChain are useful, but they hide the loop. Here every step is ~100 lines of readable Go (`agent.go`).
- **The model is untrusted input.** Tool arguments come from the model, and the model can be manipulated (prompt injection). So:
  - `read_file` refuses absolute paths, `../` tricks and symlinks that point outside the workspace.
  - The calculator only understands arithmetic. There is nothing to "escape" into.
  - The CEP is validated (8 digits) before any request is made.
- **Errors go back to the model.** If a tool fails, the error text is sent to the model as the tool result, so it can recover or explain honestly instead of inventing an answer.
- **A hard step limit** (`-max-steps`, default 8). An agent must never loop forever.
- **The model is an interface** (`ChatModel`). The tests use a fake model that replays scripted replies, so the loop is tested without any AI running.

## Running it

Requirements: [Go](https://go.dev/dl/) 1.22+ and [Ollama](https://ollama.com) with a model that supports tool calling.

```bash
ollama pull qwen3:8b
go build -o agente.exe .
./agente.exe                 # interactive mode
./agente.exe -q "Que dia da semana é hoje?"   # one question
```

On Windows you can also double-click **`Rodar agente.bat`**.

| Flag | Default | |
| --- | --- | --- |
| `-model` | `qwen3:8b` | Any Ollama model with tool support |
| `-host` | `http://localhost:11434` | Ollama URL |
| `-workspace` | `workspace` | The only folder `read_file` can read |
| `-max-steps` | `8` | Tool rounds per question |
| `-think` | `false` | Let the model reason first (slower) |

Inside the chat: `/help` shows example questions, `/reset` clears the conversation, `/exit` quits.

## Tests

```bash
go test ./...
```

They cover the calculator (including malicious input), the file sandbox (path traversal attempts), the CEP tool (against a fake HTTP server) and the agent loop itself (tool results are sent back, errors reach the model, the step limit stops runaway loops).

## What I learned / limitations

- **Small local models don't always follow the rules.** The system prompt says to use the calculator for *every* calculation, but when asked "how many days until December 31st?", the model did the subtraction in its head (it got it right, but it could have been wrong). Instructions are suggestions; only code is a guarantee.
- **Tool descriptions matter more than I expected.** Telling the model *how* to write a percentage (`2340*0.15`) in the calculator description removed a whole class of mistakes.
- **"Thinking" mode is a trade-off.** With `-think` the model plans better, but takes noticeably longer on a consumer GPU.
- Conversation history grows forever within a session (no summarisation or trimming yet).
- No streaming: the answer appears all at once.

## Next steps

- [ ] Record a demo GIF
- [ ] Stream the answer token by token
- [ ] Ask for confirmation before tools that change things (human-in-the-loop)
- [ ] Trim the history when it gets too long
