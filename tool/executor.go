package tool

import (
	"context"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"
	"strconv"

	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
)

// DefaultMaxResultLen é o tamanho máximo, em bytes, do resultado devolvido ao modelo.
const DefaultMaxResultLen = 2000

// Executor é o ToolExecutor do domínio: valida os argumentos, confere a
// allowlist e as pré-condições e executa as chamadas em série, na ordem
// pedida (nunca em paralelo).
type Executor struct {
	reg          *Registry
	maxResultLen int
}

// NewExecutor cria o executor sobre o registro.
func NewExecutor(reg *Registry) *Executor {
	return &Executor{reg: reg, maxResultLen: DefaultMaxResultLen}
}

// CallResult é o resultado de uma chamada, a devolver ao modelo.
type CallResult struct {
	Call    llm.ToolCall
	Content string
	IsError bool
}

// Outcome é o resultado de uma rodada de chamadas.
type Outcome struct {
	Results []CallResult
	// Replies são as mensagens ao usuário produzidas pelas ferramentas.
	Replies []message.Message
	// Terminal indica que uma ferramenta terminal encerrou o turno.
	Terminal bool
}

// Execute roda as chamadas em série. Chamadas depois de uma ferramenta
// terminal não são executadas e recebem um resultado de erro.
func (e *Executor) Execute(ctx context.Context, tc Context, calls []llm.ToolCall, allow []string) Outcome {
	var out Outcome
	for i, c := range calls {
		if out.Terminal {
			out.Results = append(out.Results, CallResult{Call: c, Content: "ignorada: o turno já foi encerrado", IsError: true})
			continue
		}
		if err := ctx.Err(); err != nil {
			out.Results = append(out.Results, CallResult{Call: c, Content: err.Error(), IsError: true})
			continue
		}
		sctx, span := telemetry.Start(ctx, "tool.call", telemetry.String("tool.name", c.Name), telemetry.Redacted(telemetry.String("tool.args", string(c.Args))))
		res, term := e.one(sctx, tc, c, i, allow)
		span.SetAttributes(telemetry.Bool("tool.error", res.IsError), telemetry.Bool("tool.terminal", term))
		if res.IsError {
			span.AddEvent("tool.failed", telemetry.Redacted(telemetry.String("tool.error_text", res.Content)))
		}
		span.End()
		out.Results = append(out.Results, CallResult{Call: c, Content: e.clip(res.Content), IsError: res.IsError})
		out.Replies = append(out.Replies, res.Replies...)
		if term {
			out.Terminal = true
		}
	}
	return out
}

func (e *Executor) one(ctx context.Context, tc Context, c llm.ToolCall, index int, allow []string) (Result, bool) {
	fail := func(msg string) (Result, bool) { return Result{Content: msg, IsError: true}, false }
	if ok, why := e.reg.permitted(c.Name, allow, tc.Session.State); !ok {
		return fail(why + ": " + c.Name)
	}
	t, _ := e.reg.Get(c.Name)
	spec := t.Spec()
	if err := ValidateArgs(spec.Schema, c.Args); err != nil {
		return fail("argumentos inválidos: " + err.Error())
	}
	call := Call{ID: c.ID, Name: c.Name, Args: c.Args, IdempotencyKey: tc.Message.ID + "#" + strconv.Itoa(index)}
	if p, ok := t.(Preconditioner); ok {
		if err := p.Precondition(tc, call); err != nil {
			return fail("pré-condição não atendida: " + err.Error())
		}
	}
	res, err := t.Execute(ctx, tc, call)
	if err != nil {
		return fail(fmt.Sprintf("erro: %v", err))
	}
	return res, (spec.Terminal || res.End) && !res.IsError
}

func (e *Executor) clip(s string) string {
	if len(s) <= e.maxResultLen {
		return s
	}
	return s[:e.maxResultLen] + "…"
}

var _ = domain.ErrInvalidConfig
