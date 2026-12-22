package gobotlib

import (
	"context"
	"errors"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/agent"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

// Bot processa mensagens e devolve o Result. Quem entrega as respostas é o
// runtime (pacote runtime) ou a aplicação. O Bot é seguro para uso concorrente
// desde que as mensagens da mesma conversa não sejam processadas ao mesmo
// tempo (o runtime garante isso com o Locker).
type Bot struct {
	sessions   SessionStore
	cfg        config
	byName     map[string]flow.Flow
	programmed engine.Engine
}

// New cria o Bot e valida a composição, falhando cedo:
//   - sem fluxos, ou nomes de fluxo duplicados;
//   - fluxo com form sem SubmissionSink;
//   - motor guiado/híbrido sem Decider; agente sem LLM;
//   - campo usado pela camada de decisão sem form.Describe/form.Bands;
//   - fluxo guiado ou híbrido sem flow.WithDecisionBands para as perguntas de fluxo;
//   - chave de mensagem do form inexistente no catálogo;
//   - ferramentas duplicadas ou com nome reservado.
func New(sessions SessionStore, opts ...Option) (*Bot, error) {
	if sessions == nil {
		return nil, fmt.Errorf("%w: SessionStore é obrigatório", ErrInvalidConfig)
	}
	cfg := config{failLimit: 3, ttl: time.Hour, maxAttempts: 3, historySize: 10}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.engine == nil {
		cfg.engine = programmed.New()
	}
	if cfg.catalog == nil {
		cfg.catalog = message.NewCatalog()
	}
	if cfg.clock == nil {
		cfg.clock = SystemClock{}
	}
	if cfg.logger == nil {
		cfg.logger = slog.New(slog.DiscardHandler)
	}
	if cfg.failLimit < 1 || cfg.maxAttempts < 1 || cfg.ttl <= 0 || cfg.historySize < 0 {
		return nil, fmt.Errorf("%w: limites devem ser positivos", ErrInvalidConfig)
	}
	b := &Bot{sessions: sessions, cfg: cfg, byName: map[string]flow.Flow{}, programmed: programmed.New()}
	if err := b.validate(); err != nil {
		return nil, err
	}
	return b, nil
}

func (b *Bot) validate() error {
	c := b.cfg
	if len(c.flows) == 0 {
		return fmt.Errorf("%w: nenhum fluxo registrado (WithFlows)", ErrNoFlow)
	}
	req := engine.RequirementsOf(c.engine)
	if req.Decider && c.decider == nil {
		return fmt.Errorf("%w: o motor exige um Decider (WithDecider)", ErrInvalidConfig)
	}
	if req.LLM && c.llm == nil {
		return fmt.Errorf("%w: o motor exige um LLM (WithLLM)", ErrInvalidConfig)
	}
	needBands := req.FieldBands || (c.decider != nil && req.Agent)
	var errs []error
	for _, f := range c.flows {
		if _, dup := b.byName[f.Name]; dup {
			errs = append(errs, fmt.Errorf("%w: fluxo %q duplicado", ErrInvalidConfig, f.Name))
			continue
		}
		b.byName[f.Name] = f
		if f.UsesAgent() && !req.Agent {
			errs = append(errs, fmt.Errorf("%w: fluxo %q usa o modo agente, que o motor configurado não suporta", ErrInvalidConfig, f.Name))
		}
		if f.Form == nil {
			if !req.Agent {
				errs = append(errs, fmt.Errorf("%w: fluxo %q sem form exige um motor com agente", ErrInvalidConfig, f.Name))
			}
			continue
		}
		if c.sink == nil {
			errs = append(errs, fmt.Errorf("%w: fluxo %q tem form e não há SubmissionSink (WithSubmissionSink)", ErrInvalidConfig, f.Name))
		}
		if needBands {
			for _, fi := range f.Form.Fields() {
				if !fi.UsedByDecisions() {
					continue
				}
				if !fi.HasBands {
					errs = append(errs, fmt.Errorf("%w: fluxo %q, campo %q usado pela camada de decisão sem form.Bands", ErrInvalidConfig, f.Name, fi.Name))
				}
				if fi.Describe == "" {
					errs = append(errs, fmt.Errorf("%w: fluxo %q, campo %q usado pela camada de decisão sem form.Describe", ErrInvalidConfig, f.Name, fi.Name))
				}
			}
		}
		if !f.UsesAgent() {
			for _, q := range req.FlowQuestions {
				if _, ok := f.Bands[q]; !ok {
					errs = append(errs, fmt.Errorf("%w: fluxo %q sem faixa para a pergunta %q (flow.WithDecisionBands)", ErrInvalidConfig, f.Name, q))
				}
			}
		}
		keys := []string{f.Form.ConfirmKey()}
		if f.Greeting != "" {
			keys = append(keys, f.Greeting)
		}
		for _, fi := range f.Form.Fields() {
			keys = append(keys, fi.Ask)
		}
		for _, k := range keys {
			if !c.catalog.Has(k) {
				errs = append(errs, fmt.Errorf("%w: fluxo %q usa a mensagem %q, que não existe no catálogo", ErrInvalidConfig, f.Name, k))
			}
		}
	}
	if _, err := tool.NewRegistry(c.tools...); err != nil {
		errs = append(errs, err)
	}
	for _, t := range c.tools {
		if t != nil && slices.Contains(agent.ReservedToolNames(), t.Spec().Name) {
			errs = append(errs, fmt.Errorf("%w: ferramenta %q usa um nome reservado", ErrInvalidConfig, t.Spec().Name))
		}
	}
	return errors.Join(errs...)
}

// HasActiveSession informa se há sessão ativa (coletando ou confirmando) para
// a conversa. O runtime usa esse resultado para escolher a janela do debounce:
// conversa nova ou sessão expirada usa a janela maior.
func (b *Bot) HasActiveSession(ctx context.Context, conversationKey string) (bool, error) {
	s, ok, err := b.sessions.Get(ctx, conversationKey)
	if err != nil {
		return false, fmt.Errorf("gobotlib: consultar sessão: %w", err)
	}
	return ok && s.Active(), nil
}

// Handle processa uma mensagem como um turno e devolve o Result.
//
// É idempotente: se o ID da mensagem for igual a LastMessageID da sessão,
// devolve as PendingReplies sem reprocessar.
func (b *Bot) Handle(ctx context.Context, in InboundMessage) (Result, error) {
	return b.HandleBatch(ctx, []InboundMessage{in})
}

// HandleBatch processa as mensagens acumuladas pelo debounce como um único
// turno, com o texto combinado na ordem de chegada. A idempotência usa o ID da
// última mensagem do lote. Todas as mensagens devem ser da mesma conversa.
func (b *Bot) HandleBatch(ctx context.Context, ins []InboundMessage) (Result, error) {
	if b.cfg.tracer != nil {
		ctx = telemetry.WithTracer(ctx, b.cfg.tracer)
	}
	ctx, span := telemetry.Start(ctx, "gobotlib.handle", telemetry.Int("batch.size", len(ins)))
	defer span.End()
	res, err := b.handleBatch(ctx, ins)
	if err != nil {
		span.RecordError(err)
	}
	span.SetAttributes(telemetry.Int("replies", len(res.Messages)), telemetry.Bool("submitted", res.Submission != nil))
	for _, e := range res.Events {
		attrs := make([]telemetry.Attr, 0, len(e.Fields))
		for k, v := range e.Fields {
			attrs = append(attrs, telemetry.Debug(telemetry.String(k, v)))
		}
		span.AddEvent(e.Name, attrs...)
	}
	return res, err
}

func (b *Bot) handleBatch(ctx context.Context, ins []InboundMessage) (Result, error) {
	if len(ins) == 0 {
		return Result{}, ErrEmptyBatch
	}
	key := ins[0].ConversationKey()
	for _, m := range ins {
		if m.ConversationKey() != key {
			return Result{}, fmt.Errorf("%w: %q e %q", ErrMixedConversations, key, m.ConversationKey())
		}
	}
	last := ins[len(ins)-1]
	if last.ID == "" {
		return Result{}, fmt.Errorf("%w: mensagem sem ID", ErrInvalidMessage)
	}

	stored, found, err := b.getSession(ctx, key)
	if err != nil {
		return Result{}, fmt.Errorf("gobotlib: carregar sessão: %w", err)
	}
	if found && stored.LastMessageID == last.ID {
		return Result{Messages: slices.Clone(stored.PendingReplies), Events: []Event{b.event(&stored, last.ID, EventReplayed, nil)}}, nil
	}

	ev := &events{}
	hist := b.recent(ctx, key, ev, last.ID)
	b.recordInbound(ctx, key, ins, ev)
	in := combine(ins)

	var s Session
	var fl flow.Flow
	switch {
	case found && stored.Active():
		s = stored.Clone()
		var ok bool
		if fl, ok = b.byName[s.FlowName]; !ok {
			return Result{}, fmt.Errorf("%w: a sessão usa o fluxo %q, que não está registrado", ErrNoFlow, s.FlowName)
		}
	case found && strings.HasPrefix(in.Payload(), engine.PayloadPrefix):
		// Clique atrasado ou duplicado num botão de um atendimento já encerrado.
		return b.finishClosed(ctx, stored, last, ev)
	default:
		var ok bool
		if fl, ok = b.pick(in); !ok {
			return b.noFlow(ctx, last, ev), nil
		}
		s = b.newSession(fl, key, ins[0], stored.Version)
		ev.add(b.event(&s, last.ID, EventFlowStarted, map[string]string{"flow": fl.Name}))
	}

	env := b.env(fl, hist, last.ID)
	eng := b.cfg.engine
	if s.LockedToProgrammed {
		eng = b.programmed
	}
	sctx, espan := telemetry.Start(ctx, "engine.step", telemetry.String("flow", fl.Name), telemetry.String("engine.state", string(s.State)),
		telemetry.Bool("engine.locked_to_programmed", s.LockedToProgrammed))
	step, err := eng.Step(sctx, env, &s, in)
	espan.SetAttributes(telemetry.String("engine.name", s.LastEngine), telemetry.Int("engine.messages", len(step.Messages)))
	if err != nil {
		espan.RecordError(err)
	}
	espan.End()
	if err != nil {
		return Result{}, fmt.Errorf("gobotlib: motor: %w", err)
	}
	ev.add(step.Events...)

	var sub *Submission
	if step.Submit {
		// O form só é submetido pelo payload do botão de confirmação. A checagem
		// é do Bot, não do motor: nenhum motor consegue submeter de outro modo.
		if in.Payload() != engine.PayloadConfirm || stored.State != StateConfirming {
			b.cfg.logger.Error("motor pediu Submit sem a confirmação do usuário; ignorado", "conversation", key)
			step.Submit = false
		}
	}
	if step.Submit {
		sub, err = b.submit(ctx, fl, &s)
		if err != nil {
			return Result{}, err
		}
		ev.add(b.event(&s, last.ID, EventFormSubmitted, map[string]string{"flow": fl.Name}))
	}

	if fl.Form != nil && sub == nil && s.State == StateCompleted {
		// Só o envio confirmado conclui um fluxo com form; um motor não pode
		// marcar a sessão como concluída por conta própria.
		return Result{}, fmt.Errorf("%w: o motor marcou a sessão como concluída sem a confirmação do usuário", ErrInvalidConfig)
	}

	out := b.render(ctx, env, &s, step.Messages, last)
	s.PendingReplies, s.LastMessageID, s.UpdatedAt = out, last.ID, b.cfg.clock.Now()
	if err := b.saveSession(ctx, &s); err != nil {
		return Result{}, fmt.Errorf("gobotlib: salvar sessão: %w", err)
	}
	b.recordOutbound(ctx, key, out, ev)
	return b.result(ctx, out, sub, ev), nil
}

func (b *Bot) newSession(fl flow.Flow, key string, first InboundMessage, version int64) Session {
	now := b.cfg.clock.Now()
	s := Session{ID: key + "#" + first.ID, ConversationKey: key, FlowName: fl.Name, State: StateCollecting, Version: version, CreatedAt: now, UpdatedAt: now}
	if fl.Form != nil {
		s.Draft = fl.Form.NewDraft()
	}
	return s
}

// pick escolhe o fluxo: o primeiro cujo gatilho casa; senão o primeiro fluxo
// sem gatilhos (o padrão).
func (b *Bot) pick(in InboundMessage) (flow.Flow, bool) {
	for _, f := range b.cfg.flows {
		if f.Matches(in) {
			return f, true
		}
	}
	for _, f := range b.cfg.flows {
		if f.IsDefault() {
			return f, true
		}
	}
	return flow.Flow{}, false
}

func (b *Bot) env(fl flow.Flow, hist []Entry, trace string) *engine.Env {
	return &engine.Env{Flow: fl, Catalog: b.cfg.catalog, Decider: b.cfg.decider, LLM: b.cfg.llm, Knowledge: b.cfg.knowledge,
		Tools: b.cfg.tools, Clock: b.cfg.clock, Logger: b.cfg.logger, MaxAttempts: b.cfg.maxAttempts, LLMFailureLimit: b.cfg.failLimit,
		History: hist, TraceID: trace}
}

// submit entrega o form ao SubmissionSink (passo 1 da seção 9.3) e marca a
// sessão como concluída. Receber o mesmo SessionID de novo é seguro (contrato do sink).
func (b *Bot) submit(ctx context.Context, fl flow.Flow, s *Session) (*Submission, error) {
	typed, err := fl.Form.Complete(s.Draft, s.FilledFields)
	if err != nil {
		return nil, fmt.Errorf("gobotlib: validar o form na confirmação: %w", err)
	}
	sub := Submission{SessionID: s.ID, ConversationKey: s.ConversationKey, FlowName: fl.Name, Form: typed, SubmittedAt: b.cfg.clock.Now()}
	sctx, span := telemetry.Start(ctx, "submission.submit", telemetry.String("flow", fl.Name))
	err = b.cfg.sink.Submit(sctx, sub)
	if err != nil {
		span.RecordError(err)
	}
	span.End()
	if err != nil {
		return nil, fmt.Errorf("gobotlib: entregar o form ao SubmissionSink: %w", err)
	}
	s.State, s.CurrentField = StateCompleted, ""
	return &sub, nil
}

// render converte as mensagens do motor em respostas do canal. Todo turno
// produz ao menos uma resposta: sem mensagens, vale a pergunta fixa do passo.
func (b *Bot) render(ctx context.Context, env *engine.Env, s *Session, msgs []message.Message, last InboundMessage) []OutboundMessage {
	if len(msgs) == 0 {
		msgs = []message.Message{{Key: "info.retry"}}
		if env.Flow.Form != nil && s.Active() {
			msgs = engine.Prompt(env, s)
		}
	}
	out := make([]OutboundMessage, 0, len(msgs))
	for i, m := range msgs {
		body, err := b.cfg.catalog.Render(ctx, m)
		if err != nil {
			b.cfg.logger.Error("mensagem inválida; usando texto genérico", "key", m.Key, "error", err)
			body = OutboundText{Body: b.cfg.catalog.Text("info.retry", "Não entendi. Pode repetir?")}
		}
		out = append(out, OutboundMessage{ID: OutboundID(last.ID, i), Channel: last.Channel, AccountID: last.AccountID, To: last.From.ID, Body: body})
	}
	return out
}

func (b *Bot) noFlow(ctx context.Context, last InboundMessage, ev *events) Result {
	s := Session{ConversationKey: last.ConversationKey()}
	body, _ := b.cfg.catalog.Render(ctx, message.Message{Key: "info.no_flow"})
	out := []OutboundMessage{{ID: OutboundID(last.ID, 0), Channel: last.Channel, AccountID: last.AccountID, To: last.From.ID, Body: body}}
	b.recordOutbound(ctx, s.ConversationKey, out, ev)
	return b.result(ctx, out, nil, ev)
}

func (b *Bot) finishClosed(ctx context.Context, s Session, last InboundMessage, ev *events) (Result, error) {
	s = s.Clone()
	body, _ := b.cfg.catalog.Render(ctx, message.Message{Key: "info.session_closed"})
	out := []OutboundMessage{{ID: OutboundID(last.ID, 0), Channel: last.Channel, AccountID: last.AccountID, To: last.From.ID, Body: body}}
	s.PendingReplies, s.LastMessageID, s.UpdatedAt = out, last.ID, b.cfg.clock.Now()
	if err := b.saveSession(ctx, &s); err != nil {
		return Result{}, fmt.Errorf("gobotlib: salvar sessão: %w", err)
	}
	b.recordOutbound(ctx, s.ConversationKey, out, ev)
	return b.result(ctx, out, nil, ev), nil
}

func (b *Bot) result(ctx context.Context, out []OutboundMessage, sub *Submission, ev *events) Result {
	for _, e := range ev.list {
		for _, h := range b.cfg.hooks {
			b.callHook(ctx, h, e)
		}
	}
	return Result{Messages: out, Submission: sub, Events: ev.list}
}

// combine junta o lote num único turno: o texto combinado na ordem de chegada.
// Um clique de botão ou de lista na última posição tem prioridade e vale sozinho
// (o payload nunca se mistura com texto).
func combine(ins []InboundMessage) InboundMessage {
	last := ins[len(ins)-1]
	if len(ins) == 1 {
		return last
	}
	switch last.Content.(type) {
	case ButtonReply, ListReply:
		return last
	}
	var parts []string
	for _, m := range ins {
		switch m.Content.(type) {
		case Text, Media:
			if t := strings.TrimSpace(m.PlainText()); t != "" {
				parts = append(parts, t)
			}
		}
	}
	if len(parts) == 0 {
		return last
	}
	last.Content = Text{Body: strings.Join(parts, "\n")}
	return last
}

// callHook chama o gancho isolando panics: um hook com defeito não pode
// derrubar um turno que já foi salvo.
func (b *Bot) callHook(ctx context.Context, h Hook, e Event) {
	defer func() {
		if r := recover(); r != nil {
			b.cfg.logger.Error("hook com panic; ignorado", "event", e.Name, "panic", fmt.Sprint(r))
		}
	}()
	h(ctx, e)
}

func (b *Bot) getSession(ctx context.Context, key string) (Session, bool, error) {
	ctx, span := telemetry.Start(ctx, "session.get")
	defer span.End()
	s, ok, err := b.sessions.Get(ctx, key)
	if err != nil {
		span.RecordError(err)
	}
	span.SetAttributes(telemetry.Bool("session.found", ok))
	return s, ok, err
}

func (b *Bot) saveSession(ctx context.Context, s *Session) error {
	ctx, span := telemetry.Start(ctx, "session.save", telemetry.Debug(telemetry.String("session.state", string(s.State))))
	defer span.End()
	err := b.sessions.Save(ctx, s, b.cfg.ttl)
	if err != nil {
		span.RecordError(err)
	}
	return err
}
