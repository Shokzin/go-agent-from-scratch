package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"unicode/utf8"
)

const (
	reset  = "\033[0m"
	dim    = "\033[2m"
	bold   = "\033[1m"
	cyan   = "\033[36m"
	yellow = "\033[33m"
	green  = "\033[32m"
	red    = "\033[31m"
)

func main() {
	host := flag.String("host", envOr("OLLAMA_HOST_URL", "http://localhost:11434"), "Ollama server URL")
	model := flag.String("model", envOr("AGENT_MODEL", "qwen3:8b"), "Ollama model (must support tool calling)")
	think := flag.Bool("think", false, "let the model reason before answering (slower)")
	workspace := flag.String("workspace", "workspace", "folder the read_file tool is allowed to read")
	maxSteps := flag.Int("max-steps", 8, "maximum tool rounds per question")
	question := flag.String("q", "", "ask a single question and exit")
	flag.Parse()

	agent := NewAgent(
		NewOllamaClient(*host, *model, *think),
		[]Tool{
			CalculatorTool{},
			CEPTool{},
			DateTimeTool{},
			ReadFileTool{Root: *workspace},
		},
		*maxSteps,
	)
	agent.OnStep = printStep

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	if *question != "" {
		os.Exit(ask(ctx, agent, *question))
	}

	fmt.Printf("%sgo-agent-from-scratch%s  model: %s\n", bold, reset, *model)
	printHelp()
	in := bufio.NewScanner(os.Stdin)
	for {
		fmt.Printf("%syou ›%s ", cyan, reset)
		if !in.Scan() {
			return
		}
		line := strings.TrimSpace(in.Text())
		switch line {
		case "":
			continue
		case "/exit", "/quit", "/sair":
			return
		case "/reset":
			agent.Reset()
			fmt.Println(dim + "conversation cleared" + reset)
			continue
		case "/help", "/ajuda":
			printHelp()
			continue
		}
		ask(ctx, agent, line)
		fmt.Println()
	}
}

func ask(ctx context.Context, agent *Agent, q string) int {
	answer, err := agent.Ask(ctx, q)
	if err != nil {
		fmt.Printf("%serror:%s %v\n", red, reset, err)
		return 1
	}
	fmt.Printf("%sagent ›%s %s\n", green, reset, answer)
	return 0
}

func printHelp() {
	fmt.Println(dim + `
There is no database: the agent only knows what its tools give it.
Tools: calculator · lookup_cep (Brazilian postal codes) · current_datetime · read_file (workspace folder)

Try asking:
  • quanto é 15% de 2340 e qual o endereço do CEP 01001-000?
  • lê o arquivo de compras e me diz o total
  • que dia da semana é hoje? quantos dias faltam pro natal?
  • quais arquivos tem na pasta?
  • se eu guardar R$ 350 por mês, quanto tenho em 2 anos?

Commands: /help  /reset  /exit
` + reset)
}

func printStep(s Step) {
	switch s.Kind {
	case "tool_call":
		fmt.Printf("%s  🔧 %s(%s)%s\n", yellow, s.Tool, s.Detail, reset)
	case "tool_result":
		fmt.Printf("%s     ↳ %s%s\n", dim, shorten(s.Detail, 160), reset)
	case "tool_error":
		fmt.Printf("%s     ↳ error: %s%s\n", red, s.Detail, reset)
	}
}

func shorten(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
