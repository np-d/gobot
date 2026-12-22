// Package guided implementa o interpretador guiado por decisão (seção 13.2):
// um Choice "rota" sobre as ações permitidas escolhe a próxima ação, extrações
// preenchem vários campos por mensagem e o código executa. O LLM só aparece na
// ação "duvida" (RAG).
//
// Os modelos de decisão decidem, o código age. Nenhuma ação automática é
// tomada com resposta em BandReject ou Refused, e "confirmar" nunca é uma
// opção do modelo: a confirmação final é só pelo botão.
package guided

import (
	"context"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
)

// Turn é o contexto de um turno do motor guiado, entregue aos handlers de ação.
type Turn struct {
	Env     *engine.Env
	Session *domain.Session
	In      domain.InboundMessage
	// Text é o texto da mensagem (já sem espaços nas pontas).
	Text string
	// State é o estado enviado aos modelos.
	State decision.State
	// Router e Extractor são as respostas das duas chamadas paralelas.
	Router    map[string]decision.Answer
	Extractor map[string]decision.Answer
	// Started é false no primeiro turno do fluxo.
	Started bool
}

// ActionHandler executa uma ação do Choice "rota".
type ActionHandler func(ctx context.Context, t *Turn) (engine.StepResult, error)

// Engine é o motor guiado.
type Engine struct {
	fallback engine.Engine
	agent    engine.Engine
	handlers map[string]ActionHandler
}

// Option configura o motor.
type Option func(*Engine)

// WithFallback define o motor usado quando a camada de decisão falha (padrão: programado).
func WithFallback(e engine.Engine) Option { return func(g *Engine) { g.fallback = e } }

// WithAgent liga o modo agente para a ação "tarefa_aberta" e para fluxos com
// goal em modo agente.
func WithAgent(e engine.Engine) Option { return func(g *Engine) { g.agent = e } }

// WithHandler substitui ou acrescenta o handler de uma ação.
func WithHandler(action string, h ActionHandler) Option {
	return func(g *Engine) { g.handlers[action] = h }
}

// New cria o motor guiado.
func New(opts ...Option) *Engine {
	g := &Engine{fallback: programmed.New(), handlers: map[string]ActionHandler{}}
	g.handlers[decision.ActionAnswerField] = answerField
	g.handlers[decision.ActionDoubt] = doubt
	g.handlers[decision.ActionFixField] = fixField
	g.handlers[decision.ActionCancel] = func(_ context.Context, t *Turn) (engine.StepResult, error) {
		return engine.RequestCancel(t.Env, t.Session), nil
	}
	g.handlers[decision.ActionHuman] = func(_ context.Context, t *Turn) (engine.StepResult, error) {
		return engine.Handoff(t.Env, t.Session, "handoff.human"), nil
	}
	g.handlers[decision.ActionOutOfScope] = func(_ context.Context, t *Turn) (engine.StepResult, error) {
		return engine.StepResult{Messages: append([]message.Message{{Key: "info.out_of_scope"}}, engine.Prompt(t.Env, t.Session)...)}, nil
	}
	g.handlers[decision.ActionOpenTask] = g.openTask
	for _, o := range opts {
		o(g)
	}
	return g
}

// Requirements implementa engine.RequirementsProvider.
func (g *Engine) Requirements() engine.Requirements {
	r := engine.Requirements{FieldBands: true, Decider: true, FlowQuestions: decision.FlowQuestionKeys()}
	if g.agent != nil {
		r.Agent = true
		r = r.Merge(engine.RequirementsOf(g.agent))
	}
	return r.Merge(engine.RequirementsOf(g.fallback))
}

func (g *Engine) openTask(ctx context.Context, t *Turn) (engine.StepResult, error) {
	if g.agent == nil || !t.Env.Flow.OpenTaskAllowed() {
		return g.handlers[decision.ActionOutOfScope](ctx, t)
	}
	t.Session.InAgent = true
	return g.agent.Step(ctx, t.Env, t.Session, t.In)
}

// Step implementa engine.Engine.
func (g *Engine) Step(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) (engine.StepResult, error) {
	if g.agent != nil && (s.InAgent || env.Flow.UsesAgent()) {
		return g.agent.Step(ctx, env, s, in)
	}
	if env.Flow.Form == nil || env.Decider == nil {
		return g.fallback.Step(ctx, env, s, in)
	}
	s.LastEngine = "guided"
	text := strings.TrimSpace(in.PlainText())
	if in.Payload() != "" && strings.HasPrefix(in.Payload(), engine.PayloadPrefix) || text == "" ||
		engine.Command(text) != "" || s.AwaitingCancel || s.PendingValue != nil {
		return g.fallback.Step(ctx, env, s, in)
	}
	if !s.Started {
		if s.CurrentField == "" {
			s.CurrentField = engine.FirstMissing(env, s)
		}
	}
	if cur, ok := env.Flow.Form.Field(s.CurrentField); ok && cur.Step == form.StepProgrammed && s.State == domain.StateCollecting {
		return g.fallback.Step(ctx, env, s, in)
	}
	if s.State != domain.StateCollecting && s.State != domain.StateConfirming {
		return g.fallback.Step(ctx, env, s, in)
	}

	t := &Turn{Env: env, Session: s, In: in, Text: text, State: engine.BuildState(env, s, in), Started: s.Started}
	qs := decision.TurnQuestions(env.Flow.Form, *s, decision.WithOpenTask(env.Flow.OpenTaskAllowed() && g.agent != nil))
	by := decision.SplitByRole(qs)
	routerQs := by[decision.RoleRouter]
	if !t.Started {
		routerQs = nil // primeira mensagem: só extração, sem roteamento
	}
	res := env.Decider.AskParallel(ctx, t.State, routerQs, by[decision.RoleExtractor], decision.WithTrace(env.TraceID))
	if (t.Started && res.RouterErr != nil) || (!t.Started && res.ExtractorErr != nil) {
		return g.degrade(ctx, env, s, in), nil
	}
	s.DecisionFailures = 0
	t.Router, t.Extractor = res.Router, res.Extractor
	if res.ExtractorErr != nil {
		t.Extractor = nil // sem extração neste turno; o roteador ainda vale
	}
	if !t.Started {
		return g.firstMessage(ctx, t), nil
	}
	return g.route(ctx, t)
}

// degrade cai para o motor de reserva neste turno: a camada de decisão falhou.
func (g *Engine) degrade(ctx context.Context, env *engine.Env, s *domain.Session, in domain.InboundMessage) engine.StepResult {
	s.DecisionFailures++
	r, err := g.fallback.Step(ctx, env, s, in)
	if err != nil {
		return engine.StepResult{Messages: engine.Prompt(env, s)}
	}
	r.Events = append(r.Events, env.NewEvent(s, domain.EventFallback, map[string]string{"reason": "decision_unavailable"}))
	return r
}

func (g *Engine) firstMessage(ctx context.Context, t *Turn) engine.StepResult {
	s := t.Session
	s.Started = true
	var msgs []message.Message
	if t.Env.Flow.Greeting != "" {
		msgs = append(msgs, message.Message{Key: t.Env.Flow.Greeting})
	}
	out := collect(ctx, t)
	if out.nothing() {
		return engine.StepResult{Messages: append(msgs, engine.Advance(t.Env, s)...)}
	}
	return engine.StepResult{Messages: append(msgs, out.messages(t)...), Events: out.events}
}

func (g *Engine) route(ctx context.Context, t *Turn) (engine.StepResult, error) {
	env, s := t.Env, t.Session
	bands := env.Flow.Bands
	if lvl, fb := decision.EvalScore(t.Router[decision.QFrustration], decision.FrustrationLevels(), bands[decision.QFrustration]); fb == decision.BandAct && lvl == "alta" {
		env.Decider.Outcome(ctx, env.TraceID, decision.RoleRouter, decision.QFrustration, fb, "handoff")
		return engine.Handoff(env, s, "handoff.offer"), nil
	}
	action, band := decision.EvalChoice(t.Router[decision.QRoute], bands[decision.QRoute])
	if band != decision.BandAct {
		// Faixa incerta ou recusa: nenhuma ação automática; repete o passo fixo.
		env.Decider.Outcome(ctx, env.TraceID, decision.RoleRouter, decision.QRoute, band, "retry")
		s.DecisionFailures++
		return engine.Retry(env, s), nil
	}
	env.Decider.Outcome(ctx, env.TraceID, decision.RoleRouter, decision.QRoute, band, action)
	h, ok := g.handlers[action]
	if !ok {
		s.DecisionFailures++
		return engine.Retry(env, s), nil
	}
	r, err := h(ctx, t)
	if err != nil {
		return engine.StepResult{}, err
	}
	r.Events = append(r.Events, env.NewEvent(s, domain.EventDecision, map[string]string{"action": action}))
	return r, nil
}

// collectOutcome é o resultado da tentativa de preencher campos.
type collectOutcome struct {
	accepted  []string
	pending   *message.Message
	errKey    string // erro de validação do campo atual
	events    []domain.Event
	curFailed bool
}

func (o collectOutcome) nothing() bool { return len(o.accepted) == 0 && o.pending == nil }

func (o collectOutcome) messages(t *Turn) []message.Message {
	if o.pending != nil {
		t.Session.CurrentField = t.Session.PendingValue.Field
		return []message.Message{*o.pending}
	}
	return engine.Advance(t.Env, t.Session)
}

// collect tenta preencher os campos faltantes a partir das extrações: avalia a
// faixa do campo, valida (parse → validadores), ancora no texto, verifica
// conforme form.Verify e só então grava (BandAct) ou pede confirmação (BandConfirm).
func collect(ctx context.Context, t *Turn) collectOutcome {
	env, s := t.Env, t.Session
	var out collectOutcome
	hasValueNo := false
	if a, ok := t.Router[decision.QHasValue]; ok {
		yes, band := decision.EvalNoul(a, env.Flow.Bands[decision.QHasValue])
		hasValueNo = !yes && band == decision.BandAct
	}
	fields := env.Flow.Form.Fields()
	ordered := make([]form.FieldInfo, 0, len(fields))
	for _, f := range fields {
		if f.Name == s.CurrentField {
			ordered = append(ordered, f)
		}
	}
	for _, f := range fields {
		if f.Name != s.CurrentField {
			ordered = append(ordered, f)
		}
	}
	var cands []engine.Candidate
	for _, f := range ordered {
		key := decision.PrefixExtract + f.Name
		ans, asked := t.Extractor[key]
		if !asked || s.IsFilled(f.Name) || !f.UsedByDecisions() {
			continue
		}
		var value string
		var band decision.Band
		if f.Kind == form.KindOneOf {
			value, band = decision.EvalChoice(ans, f.Bands)
		} else {
			value, band = decision.EvalExtract(ans, f.Bands)
		}
		env.Decider.Outcome(ctx, env.TraceID, decision.RoleExtractor, key, band, "extract")
		if band == decision.BandReject || (f.Name == s.CurrentField && hasValueNo && s.Started) {
			continue
		}
		if _, _, err := env.Flow.Form.SetField(s.Draft, f.Name, value); err != nil {
			if f.Name == s.CurrentField {
				out.errKey, out.curFailed = form.ErrorKey(err), true
			}
			continue
		}
		if f.Kind != form.KindOneOf && !form.Anchor(f.Extract.Kind, value, t.Text, ans.Span) {
			continue
		}
		cands = append(cands, engine.Candidate{Field: f, Value: value, Band: band, Span: ans.Span})
	}
	cands = engine.Verify(ctx, env, t.State, cands)
	for _, c := range cands { // BandAct primeiro, depois a (única) confirmação
		if c.Band != decision.BandAct {
			continue
		}
		if _, err := engine.Accept(env, s, c.Field.Name, c.Value); err == nil {
			out.accepted = append(out.accepted, c.Field.Name)
			out.events = append(out.events, env.Accepted(s, c.Field.Name))
		}
	}
	for _, c := range cands {
		if c.Band != decision.BandConfirm || out.pending != nil {
			continue
		}
		if _, shown, err := env.Flow.Form.SetField(s.Draft, c.Field.Name, c.Value); err == nil {
			m := engine.AskValueConfirmation(env, s, c.Field.Name, c.Value, shown)
			out.pending = &m
		}
	}
	return out
}

func answerField(ctx context.Context, t *Turn) (engine.StepResult, error) {
	if t.Session.State != domain.StateCollecting {
		return engine.Retry(t.Env, t.Session), nil
	}
	out := collect(ctx, t)
	if out.nothing() {
		if out.curFailed {
			return engine.Fail(t.Env, t.Session, out.errKey, t.Session.CurrentField), nil
		}
		return engine.Retry(t.Env, t.Session), nil
	}
	return engine.StepResult{Messages: out.messages(t), Events: out.events}, nil
}

func fixField(ctx context.Context, t *Turn) (engine.StepResult, error) {
	env, s := t.Env, t.Session
	name, band := decision.EvalChoice(t.Router[decision.QFieldToFix], env.Flow.Bands[decision.QFieldToFix])
	env.Decider.Outcome(ctx, env.TraceID, decision.RoleRouter, decision.QFieldToFix, band, "fix_field")
	if band != decision.BandAct || !s.IsFilled(name) {
		return engine.StepResult{Messages: []message.Message{engine.EditMenu(env, s)}}, nil
	}
	return engine.StepResult{Messages: engine.GoToField(env, s, name)}, nil
}

func doubt(ctx context.Context, t *Turn) (engine.StepResult, error) {
	env, s := t.Env, t.Session
	prompt := engine.Prompt(env, s)
	noAnswer := engine.StepResult{Messages: append([]message.Message{{Key: "info.no_answer"}}, prompt...)}
	if env.Knowledge == nil || env.LLM == nil {
		return noAnswer, nil
	}
	snips, err := env.Knowledge.Search(ctx, t.Text, 3)
	if err != nil || len(snips) == 0 {
		return noAnswer, nil
	}
	var b strings.Builder
	for _, sn := range snips {
		b.WriteString("- " + sn.Text + "\n")
	}
	turn, err := env.LLM.Next(ctx, llm.ModelRequest{
		System:   "Responda a dúvida do usuário usando somente os trechos abaixo, em poucas frases. Se não houver a resposta nos trechos, diga que não sabe.\n" + b.String(),
		Messages: []llm.Message{{Role: llm.RoleUser, Content: t.Text}},
	})
	if err != nil || strings.TrimSpace(turn.Text) == "" {
		return noAnswer, nil
	}
	// O rascunho fica intacto; a pergunta do passo atual é repetida.
	return engine.StepResult{Messages: append([]message.Message{message.Free(strings.TrimSpace(turn.Text))}, prompt...)}, nil
}
