// Package hybrid implementa o motor híbrido (seção 10.5): um compositor que só
// delega aos motores programado e interpretador, segundo uma política.
//
// As políticas podem ser combinadas: a primeira que decidir vence, na ordem
// em que foram declaradas; se nenhuma decidir, vale o motor programado.
package hybrid

import (
	"context"
	"fmt"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
)

// Route é o motor escolhido para o turno.
type Route int

// Rotas possíveis.
const (
	// Programmed delega ao motor programado.
	Programmed Route = iota
	// Interpreted delega ao interpretador (guiado ou agente).
	Interpreted
)

// Policy escolhe o motor de um turno. decided=false significa "não tenho opinião".
type Policy interface {
	// Choose devolve a rota do turno.
	Choose(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (route Route, decided bool)
	// Requirements declara o que a política exige da composição.
	Requirements() engine.Requirements
}

type policyFunc struct {
	fn  func(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (Route, bool)
	req engine.Requirements
}

func (p policyFunc) Choose(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (Route, bool) {
	return p.fn(ctx, env, s, in)
}
func (p policyFunc) Requirements() engine.Requirements { return p.req }

// PerField delega por etapa: o campo atual declara form.Programmed() ou
// form.Interpreted(); campos sem declaração não decidem.
func PerField() Policy {
	return policyFunc{fn: func(_ context.Context, env *engine.Env, s *domain.Session, _ domain.InboundMessage) (Route, bool) {
		if env.Flow.Form == nil || s.State != domain.StateCollecting {
			return Programmed, false
		}
		fi, ok := env.Flow.Form.Field(s.CurrentField)
		if !ok {
			return Programmed, false
		}
		switch fi.Step {
		case form.StepProgrammed:
			return Programmed, true
		case form.StepInterpreted:
			return Interpreted, true
		}
		return Programmed, false
	}}
}

// PerFlow delega por fluxo: o mapa indica a rota de cada fluxo pelo nome.
func PerFlow(routes map[string]Route) Policy {
	return policyFunc{fn: func(_ context.Context, env *engine.Env, _ *domain.Session, _ domain.InboundMessage) (Route, bool) {
		r, ok := routes[env.Flow.Name]
		return r, ok
	}}
}

// Escalate começa programado e escala para o interpretador quando a conversa
// já acumulou n tentativas inválidas seguidas no passo atual (o texto não casa
// com o formato esperado).
func Escalate(afterAttempts int) Policy {
	return policyFunc{fn: func(_ context.Context, _ *engine.Env, s *domain.Session, _ domain.InboundMessage) (Route, bool) {
		if s.Attempts >= afterAttempts && afterAttempts > 0 {
			return Interpreted, true
		}
		return Programmed, false
	}}
}

// FallbackAfter cai para o programado depois de n falhas consecutivas da
// camada de decisão (erros, timeouts ou respostas na faixa de rejeição), até
// a conversa voltar a ter sucesso.
func FallbackAfter(failures int) Policy {
	return policyFunc{fn: func(_ context.Context, _ *engine.Env, s *domain.Session, _ domain.InboundMessage) (Route, bool) {
		if failures > 0 && s.DecisionFailures >= failures {
			return Programmed, true
		}
		return Programmed, false
	}}
}

// ByDecision delega por decisão: o papel Router responde o Noul "a mensagem é
// exatamente o valor pedido?". Alto (BandAct) → programado; baixo (BandAct no
// "não") → interpretador; incerto ou falha → não decide. Exige a pergunta
// "mensagem_e_o_valor" nas faixas do fluxo.
func ByDecision() Policy {
	return policyFunc{
		req: engine.Requirements{Decider: true, FlowQuestions: []string{decision.QExactValue}},
		fn: func(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (Route, bool) {
			if env.Decider == nil || env.Flow.Form == nil || s.State != domain.StateCollecting || strings.TrimSpace(in.PlainText()) == "" {
				return Programmed, false
			}
			fi, ok := env.Flow.Form.Field(s.CurrentField)
			if !ok || fi.Step == form.StepProgrammed {
				return Programmed, false
			}
			ans, err := env.Decider.Ask(ctx, decision.RoleRouter, engine.BuildState(env, s, in), map[string]decision.Question{
				decision.QExactValue: {Kind: decision.KindNoul, Instructions: "A mensagem do usuário é exatamente o valor pedido (" + fi.Describe + "), sem nenhum texto a mais?"},
			}, decision.WithTrace(env.TraceID))
			if err != nil {
				return Programmed, false
			}
			yes, band := decision.EvalNoul(ans[decision.QExactValue], env.Flow.Bands[decision.QExactValue])
			if band != decision.BandAct {
				return Programmed, false
			}
			if yes {
				return Programmed, true
			}
			return Interpreted, true
		},
	}
}

// Engine é o motor híbrido.
type Engine struct {
	programmed  engine.Engine
	interpreter engine.Engine
	policies    []Policy
}

// Option configura o motor.
type Option func(*Engine)

// WithPolicy acrescenta políticas, avaliadas na ordem declarada.
func WithPolicy(p ...Policy) Option { return func(e *Engine) { e.policies = append(e.policies, p...) } }

// New cria o híbrido sobre o motor programado e o interpretador. Sem políticas,
// vale PerField.
func New(programmed, interpreter engine.Engine, opts ...Option) *Engine {
	e := &Engine{programmed: programmed, interpreter: interpreter}
	for _, o := range opts {
		o(e)
	}
	if len(e.policies) == 0 {
		e.policies = []Policy{PerField()}
	}
	return e
}

// Requirements implementa engine.RequirementsProvider.
func (e *Engine) Requirements() engine.Requirements {
	r := engine.RequirementsOf(e.programmed).Merge(engine.RequirementsOf(e.interpreter))
	for _, p := range e.policies {
		r = r.Merge(p.Requirements())
	}
	return r
}

// Step implementa engine.Engine: só escolhe a rota e delega.
func (e *Engine) Step(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (engine.StepResult, error) {
	route := e.choose(ctx, env, s, in)
	if route == Interpreted {
		return e.interpreter.Step(ctx, env, s, in)
	}
	return e.programmed.Step(ctx, env, s, in)
}

func (e *Engine) choose(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) Route {
	// Botões da lib e fluxos/turnos já em modo agente têm rota fixa.
	if strings.HasPrefix(in.Payload(), engine.PayloadPrefix) || !s.Started && env.Flow.Form == nil {
		if env.Flow.UsesAgent() {
			return Interpreted
		}
		return Programmed
	}
	if env.Flow.UsesAgent() || s.InAgent {
		return Interpreted
	}
	for _, p := range e.policies {
		if r, ok := p.Choose(ctx, env, s, in); ok {
			return r
		}
	}
	return Programmed
}

// String descreve a composição, para logs.
func (e *Engine) String() string { return fmt.Sprintf("hybrid(%d políticas)", len(e.policies)) }
