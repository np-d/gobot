// Package agent implementa o interpretador em modo agente (seção 13.3): o LLM
// conduz um goal aberto com tool calling, num loop executado pelo domínio.
//
// O domínio roda o loop e o adaptador do LLM faz uma chamada por vez
// (llm.Model.Next). O modelo decide como encerrar o turno: com texto livre ou
// com uma ferramenta terminal. As chamadas de ferramenta rodam sempre em
// série, na ordem pedida. Não existe ferramenta de gravação: o form só é
// submetido pelo botão "Confirmar", no caminho programado.
//
// # Gancho DeferredReply (recomendado)
//
// Configure sempre WithDeferredReply. O gancho roda no fim de todo turno,
// como um defer, qualquer que seja o motivo (texto, ferramenta terminal,
// MaxSteps, erro ou fallback), e define as respostas finais. Use ReplyAlways
// para completar ou substituir sempre (padronizar o tom, acrescentar a pergunta
// do próximo campo) e ReplyIfMissing para agir só quando o turno terminou sem
// resposta. Sem gancho e sem resposta no turno, o motor cai no fallback: a
// pergunta fixa do passo atual.
package agent

import (
	"context"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"
	"slices"
	"strings"

	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

// EndReason é o motivo do fim do turno do agente.
type EndReason int

// Motivos de encerramento.
const (
	// EndText: o modelo respondeu com texto livre.
	EndText EndReason = iota
	// EndTerminalTool: o modelo chamou uma ferramenta terminal.
	EndTerminalTool
	// EndMaxSteps: o limite de passos foi atingido.
	EndMaxSteps
	// EndError: o LLM falhou (erro ou timeout).
	EndError
	// EndFallback: o turno nem chegou ao LLM (conversa travada no programado ou LLM ausente).
	EndFallback
)

// String devolve o nome do motivo.
func (r EndReason) String() string {
	return [...]string{"text", "terminal_tool", "max_steps", "error", "fallback"}[r]
}

// TurnOutcome é o resultado do turno entregue ao gancho DeferredReply.
type TurnOutcome struct {
	// Replies é o que o modelo produziu (pode estar vazio).
	Replies []message.Message
	Reason  EndReason
	// Session é o estado da sessão ao fim do turno.
	Session *domain.Session
	// Err é o erro que encerrou o turno, se houver.
	Err error
}

// DeferredReply é o gancho que roda sempre no fim do turno e devolve as
// respostas finais. Um erro do gancho é registrado e as respostas do modelo
// são mantidas.
type DeferredReply func(ctx context.Context, o TurnOutcome) ([]message.Message, error)

// ReplyAlways devolve um gancho que usa sempre o resultado de fn: completa ou
// substitui as respostas do modelo (fn recebe o.Replies e pode reaproveitá-las).
func ReplyAlways(fn func(ctx context.Context, o TurnOutcome) ([]message.Message, error)) DeferredReply {
	return fn
}

// ReplyIfMissing devolve um gancho que só chama fn quando o turno terminou sem
// nenhuma resposta ao usuário; do contrário, mantém as respostas do modelo.
func ReplyIfMissing(fn func(ctx context.Context, o TurnOutcome) ([]message.Message, error)) DeferredReply {
	return func(ctx context.Context, o TurnOutcome) ([]message.Message, error) {
		if len(o.Replies) > 0 {
			return o.Replies, nil
		}
		return fn(ctx, o)
	}
}

// Agent é o motor em modo agente.
type Agent struct {
	maxSteps    int
	transcript  int
	deferred    DeferredReply
	extra       []tool.Tool
	systemExtra string
}

// Option configura o agente.
type Option func(*Agent)

// WithMaxSteps define o limite de iterações por turno (padrão 6). O Goal.MaxSteps
// do fluxo, quando > 0, tem precedência.
func WithMaxSteps(n int) Option { return func(a *Agent) { a.maxSteps = n } }

// WithDeferredReply define o gancho de fim de turno. Recomendado.
func WithDeferredReply(fn DeferredReply) Option { return func(a *Agent) { a.deferred = fn } }

// WithTranscriptLimit define quantas entradas de resumo de ferramentas a sessão guarda (padrão 20).
func WithTranscriptLimit(n int) Option { return func(a *Agent) { a.transcript = n } }

// WithTools acrescenta ferramentas de negócio, além das registradas no Bot.
func WithTools(t ...tool.Tool) Option { return func(a *Agent) { a.extra = append(a.extra, t...) } }

// WithSystemPrompt acrescenta instruções ao prompt de sistema.
func WithSystemPrompt(s string) Option { return func(a *Agent) { a.systemExtra = s } }

// New cria o agente.
func New(opts ...Option) *Agent {
	a := &Agent{maxSteps: 6, transcript: 20}
	for _, o := range opts {
		o(a)
	}
	if a.maxSteps < 1 {
		a.maxSteps = 1
	}
	if a.transcript < 0 {
		a.transcript = 0
	}
	return a
}

// Requirements implementa engine.RequirementsProvider.
func (a *Agent) Requirements() engine.Requirements {
	return engine.Requirements{LLM: true, Agent: true}
}

// Step implementa engine.Engine: um turno do agente por mensagem (ou lote).
func (a *Agent) Step(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (engine.StepResult, error) {
	s.LastEngine = "agent"
	if env.Flow.Form != nil {
		if r, ok := engine.HandleButton(env, s, in); ok {
			return r, nil
		}
		if !s.Started {
			s.Started = true
			if s.CurrentField == "" {
				s.CurrentField = engine.FirstMissing(env, s)
			}
		}
		switch engine.Command(in.PlainText()) {
		case engine.CmdCancel:
			return engine.RequestCancel(env, s), nil
		case engine.CmdHuman:
			return engine.Handoff(env, s, "handoff.human"), nil
		}
		if s.AwaitingCancel || s.PendingValue != nil {
			// Respostas sim/não a perguntas fixas seguem o caminho fixo.
			if t := strings.ToLower(strings.TrimSpace(in.PlainText())); t == "sim" || t == "não" || t == "nao" {
				return a.fixedYesNo(env, s, t == "sim"), nil
			}
		}
	}
	s.Started = true
	return a.runTurn(ctx, env, s, in), nil
}

func (a *Agent) fixedYesNo(env *engine.Env, s *domain.Session, yes bool) engine.StepResult {
	p := engine.PayloadValueNo
	switch {
	case s.AwaitingCancel && yes:
		p = engine.PayloadCancelYes
	case s.AwaitingCancel:
		p = engine.PayloadCancelNo
	case yes:
		p = engine.PayloadValueYes
	}
	r, _ := engine.HandleButton(env, s, domain.InboundMessage{Content: domain.ButtonReply{ID: p}})
	return r
}

func (a *Agent) runTurn(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) engine.StepResult {
	ts := &turnState{}
	oc := TurnOutcome{Session: s}
	var replies []message.Message
	var res engine.StepResult

	switch {
	case s.LockedToProgrammed || env.LLM == nil:
		oc.Reason = EndFallback
	default:
		replies, oc.Reason, oc.Err = a.loop(ctx, env, s, in, ts)
	}
	oc.Replies = replies

	failed := oc.Reason == EndError || oc.Reason == EndMaxSteps
	if oc.Reason == EndText || oc.Reason == EndTerminalTool {
		s.LLMFailures = 0
	}
	if failed {
		s.LLMFailures++
		env.Logger.Warn("falha do LLM no turno do agente", "reason", oc.Reason.String(), "failures", s.LLMFailures, "error", oc.Err)
		if env.LLMFailureLimit > 0 && s.LLMFailures >= env.LLMFailureLimit && !s.LockedToProgrammed {
			s.LockedToProgrammed, s.InAgent = true, false
			ts.events = append(ts.events, env.NewEvent(s, domain.EventLLMLockedOut, map[string]string{"failures": fmt.Sprint(s.LLMFailures)}))
		}
		ts.events = append(ts.events, env.NewEvent(s, domain.EventFallback, map[string]string{"reason": oc.Reason.String()}))
	}
	if oc.Reason == EndFallback {
		ts.events = append(ts.events, env.NewEvent(s, domain.EventFallback, map[string]string{"reason": "fallback"}))
	}

	// Conclusão do goal: sempre avaliada pelo código.
	if env.Flow.Done(*s) && s.Active() {
		if env.Flow.Form != nil && s.State == domain.StateCollecting && len(env.Flow.Form.MissingFields(s.FilledFields)) == 0 {
			replies = append(replies, engine.ConfirmOrDone(env, s)...)
		} else if env.Flow.Form == nil {
			s.State = domain.StateCompleted
		}
		s.InAgent = false
	} else if !env.Flow.UsesAgent() && env.Flow.Goal != nil && env.Flow.Goal.Done == nil {
		s.InAgent = false // tarefa aberta de um turno só
	}
	oc.Replies = replies

	// Gancho defer: roda sempre.
	final := replies
	if a.deferred != nil {
		out, err := a.deferred(ctx, oc)
		if err != nil {
			env.Logger.Error("DeferredReply falhou; mantendo as respostas do modelo", "error", err)
		} else {
			final = out
		}
	}
	if len(final) == 0 && env.Flow.Form != nil {
		final = engine.Prompt(env, s)
		ts.events = append(ts.events, env.NewEvent(s, domain.EventFallback, map[string]string{"reason": "no_reply"}))
	} else if len(final) == 0 {
		final = []message.Message{{Key: "info.retry"}}
	}
	res.Messages, res.Events = final, ts.events
	return res
}

// loop executa o loop do agente: uma chamada por vez ao modelo, ferramentas em série.
func (a *Agent) loop(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage, ts *turnState) ([]message.Message, EndReason, error) {
	all := append(append([]tool.Tool{}, builtins(env, ts)...), env.Tools...)
	all = append(all, a.extra...)
	reg, err := tool.NewRegistry(all...)
	if err != nil {
		return nil, EndError, err
	}
	exec := tool.NewExecutor(reg)
	var allow []string
	if g := env.Flow.Goal; g != nil {
		allow = g.Tools
		if len(allow) > 0 { // as ferramentas embutidas de resposta e controle sempre existem
			allow = append(slices.Clone(allow), builtinAlwaysAllowed...)
		}
	}
	maxSteps := a.maxSteps
	if g := env.Flow.Goal; g != nil && g.MaxSteps > 0 {
		maxSteps = g.MaxSteps
	}
	tc := tool.Context{Session: s, Message: in, Form: env.Flow.Form}
	req := llm.ModelRequest{System: a.system(env, s), Messages: a.messages(env, in), Tools: reg.Allowed(allow, s.State)}

	var replies []message.Message
	forced := false
	for step := 0; step < maxSteps; step++ {
		if step == maxSteps-1 && maxSteps > 1 {
			req.ToolChoice, forced = "reply", true // tool_choice forçado no limite
		}
		lctx, lspan := telemetry.Start(ctx, "llm.next", telemetry.Int("llm.step", step), telemetry.Int("llm.tools", len(req.Tools)), telemetry.Bool("llm.forced_reply", forced))
		turn, err := env.LLM.Next(lctx, req)
		lspan.SetAttributes(telemetry.Int("llm.tool_calls", len(turn.ToolCalls)))
		if err != nil {
			lspan.RecordError(err)
			lspan.End()
			return replies, EndError, err
		}
		lspan.End()
		if len(turn.ToolCalls) == 0 {
			if t := strings.TrimSpace(turn.Text); t != "" {
				replies = append(replies, message.Free(t))
			}
			if forced {
				return replies, EndMaxSteps, domain.ErrMaxSteps
			}
			return replies, EndText, nil
		}
		out := exec.Execute(ctx, tc, turn.ToolCalls, allow)
		a.record(env, s, out)
		replies = append(replies, out.Replies...)
		if out.Terminal {
			if forced {
				return replies, EndMaxSteps, domain.ErrMaxSteps
			}
			return replies, EndTerminalTool, nil
		}
		req.Messages = append(req.Messages, llm.Message{Role: llm.RoleAssistant, Content: turn.Text, ToolCalls: turn.ToolCalls})
		for _, r := range out.Results {
			req.Messages = append(req.Messages, llm.Message{Role: llm.RoleTool, ToolCallID: r.Call.ID, Content: r.Content})
		}
		req.Tools = reg.Allowed(allow, s.State)
		req.System = a.system(env, s)
	}
	return replies, EndMaxSteps, domain.ErrMaxSteps
}

// record guarda um resumo curto por chamada de ferramenta, limitado às últimas N entradas.
func (a *Agent) record(env *engine.Env, s *domain.Session, out tool.Outcome) {
	if a.transcript == 0 {
		return
	}
	for _, r := range out.Results {
		status := "ok"
		if r.IsError {
			status = "erro"
		}
		s.Transcript = append(s.Transcript, domain.TranscriptEntry{Tool: r.Call.Name, Summary: status + ": " + clip(r.Content, 80), At: env.Clock.Now()})
	}
	if over := len(s.Transcript) - a.transcript; over > 0 {
		s.Transcript = slices.Clone(s.Transcript[over:])
	}
}

func clip(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

func (a *Agent) system(env *engine.Env, s *domain.Session) string {
	var b strings.Builder
	b.WriteString("Você conduz um atendimento por mensagens. Seja breve e cordial.\n")
	b.WriteString("Regras: você nunca confirma nem grava dados em nome do usuário; o cadastro só é concluído quando o usuário toca no botão Confirmar. ")
	b.WriteString("Use set_fields só com valores que o usuário disse na mensagem atual. Para pedir a confirmação final, use request_confirmation. Encerre o turno com reply (ou texto) ou outra ferramenta de comunicação.\n")
	if g := env.Flow.Goal; g != nil && g.Instructions != "" {
		b.WriteString("Objetivo: " + g.Instructions + "\n")
	}
	if a.systemExtra != "" {
		b.WriteString(a.systemExtra + "\n")
	}
	if f := env.Flow.Form; f != nil {
		b.WriteString("Estado do formulário (" + f.Name() + "), situação " + string(s.State) + ":\n")
		for _, fi := range f.Fields() {
			v := "(faltando)"
			if s.IsFilled(fi.Name) {
				v, _ = f.FieldValue(s.Draft, fi.Name)
			}
			d := fi.Describe
			if d == "" {
				d = fi.Label
			}
			b.WriteString(fmt.Sprintf("- %s (%s): %s\n", fi.Name, d, v))
		}
		if s.CurrentField != "" {
			b.WriteString("Campo atual: " + s.CurrentField + "\n")
		}
	}
	if len(s.Transcript) > 0 {
		b.WriteString("Ações anteriores:\n")
		for _, t := range s.Transcript {
			b.WriteString("- " + t.Tool + ": " + t.Summary + "\n")
		}
	}
	return b.String()
}

func (a *Agent) messages(env *engine.Env, in domain.InboundMessage) []llm.Message {
	var msgs []llm.Message
	for _, e := range env.History {
		role := llm.RoleUser
		if e.Direction == domain.DirectionOut {
			role = llm.RoleAssistant
		}
		msgs = append(msgs, llm.Message{Role: role, Content: e.Text})
	}
	return append(msgs, llm.Message{Role: llm.RoleUser, Content: in.PlainText()})
}

// turnState reúne o que as ferramentas embutidas produzem durante o turno.
type turnState struct{ events []domain.Event }

// ReservedToolNames são os nomes das ferramentas embutidas; ferramentas da
// aplicação não podem usá-los.
func ReservedToolNames() []string {
	return []string{"set_fields", "clear_field", "reply", "send_message", "request_confirmation", "cancel", "handoff_human", "search_knowledge"}
}

var builtinAlwaysAllowed = []string{"reply", "send_message", "cancel", "handoff_human"}
