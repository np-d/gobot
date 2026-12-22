// Package programmed implementa o motor programado (seção 10.3): uma máquina
// de estados pura, sem nenhum modelo. Serve de fallback dos outros motores.
package programmed

import (
	"context"
	"strings"

	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/message"
)

// Engine é o motor programado. Toda decisão é um switch sobre Session.State e
// validadores determinísticos; as mensagens são sempre Fixed (ou Locked).
type Engine struct{}

// New cria o motor programado.
func New() *Engine { return &Engine{} }

// Name devolve o nome do motor, gravado em Session.LastEngine.
func (*Engine) Name() string { return "programmed" }

// Step implementa engine.Engine.
func (e *Engine) Step(_ context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (engine.StepResult, error) {
	s.LastEngine = e.Name()
	if env.Flow.Form == nil {
		return engine.StepResult{Messages: []message.Message{{Key: "info.no_flow"}}}, nil
	}
	if !s.Started {
		s.Started = true
		var msgs []message.Message
		if env.Flow.Greeting != "" {
			msgs = append(msgs, message.Message{Key: env.Flow.Greeting})
		}
		return engine.StepResult{Messages: append(msgs, engine.Advance(env, s)...)}, nil
	}
	if r, ok := engine.HandleButton(env, s, in); ok {
		return r, nil
	}
	text := strings.TrimSpace(in.PlainText())
	if _, isMedia := in.Content.(domain.Media); text == "" && (isMedia || in.Content == nil || isUnsupported(in)) {
		return engine.StepResult{Messages: append([]message.Message{{Key: "info.unsupported"}}, engine.Prompt(env, s)...)}, nil
	}
	switch engine.Command(text) {
	case engine.CmdCancel:
		return engine.RequestCancel(env, s), nil
	case engine.CmdHelp:
		return engine.StepResult{Messages: append([]message.Message{{Key: "info.help"}}, engine.Prompt(env, s)...)}, nil
	case engine.CmdHuman:
		return engine.Handoff(env, s, "handoff.human"), nil
	}
	if s.AwaitingCancel {
		return answerCancel(env, s, text), nil
	}
	if s.PendingValue != nil {
		if r, ok := answerPending(env, s, text); ok {
			return r, nil
		}
	}
	switch s.State {
	case domain.StateConfirming:
		return engine.StepResult{Messages: append([]message.Message{{Key: "confirm.use_buttons"}}, engine.Prompt(env, s)...)}, nil
	case domain.StateCollecting:
		return CollectValue(env, s, text), nil
	}
	return engine.StepResult{Messages: engine.Prompt(env, s)}, nil
}

func isUnsupported(in domain.InboundMessage) bool {
	_, ok := in.Content.(domain.Unsupported)
	return ok
}

// CollectValue aplica o texto ao campo atual pelo caminho parse → validadores →
// acessor. É usado também pelos outros motores para campos programados.
func CollectValue(env *engine.Env, s *domain.Session, text string) engine.StepResult {
	if s.CurrentField == "" {
		s.CurrentField = engine.FirstMissing(env, s)
	}
	field := s.CurrentField
	if _, err := engine.Accept(env, s, field, text); err != nil {
		return engine.Fail(env, s, form.ErrorKey(err), field)
	}
	return engine.StepResult{Messages: engine.Advance(env, s), Events: []domain.Event{env.Accepted(s, field)}}
}

func parseYesNo(text string) (yes, ok bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "sim", "s", "yes", "y", "claro":
		return true, true
	case "não", "nao", "n", "no":
		return false, true
	}
	return false, false
}

func answerCancel(env *engine.Env, s *domain.Session, text string) engine.StepResult {
	yes, ok := parseYesNo(text)
	switch {
	case !ok:
		return engine.StepResult{Messages: []message.Message{{Key: "confirm.cancel", Mode: message.Locked, Buttons: env.YesNoButtons(engine.PayloadCancelYes, engine.PayloadCancelNo)}}}
	case yes:
		return engine.DoCancel(env, s)
	}
	s.AwaitingCancel = false
	return engine.StepResult{Messages: append([]message.Message{{Key: "confirm.cancel_kept"}}, engine.Prompt(env, s)...)}
}

func answerPending(env *engine.Env, s *domain.Session, text string) (engine.StepResult, bool) {
	yes, ok := parseYesNo(text)
	if !ok {
		s.PendingValue = nil // o usuário respondeu outra coisa: trata como nova resposta
		return engine.StepResult{}, false
	}
	p := engine.PayloadValueNo
	if yes {
		p = engine.PayloadValueYes
	}
	r, _ := engine.HandleButton(env, s, domain.InboundMessage{Content: domain.ButtonReply{ID: p}})
	return r, true
}
