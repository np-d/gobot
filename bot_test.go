package gobotlib_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/agent"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/engine/hybrid"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

func TestNewValidation(t *testing.T) {
	k := gobotlibtest.NewKit()
	setCatalog(k)
	good := cadastroFlow(t)
	noBandsForm := form.New[Cadastro]("cadastro",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Describe("nome")),
		form.Confirm("confirm.summary"))
	noBands, _ := flow.New("nobands", flow.WithForm(noBandsForm), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()))
	noDescribeForm := form.New[Cadastro]("cadastro",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Bands(gobotlibtest.CadastroBands())))
	noDescribe, _ := flow.New("nodescribe", flow.WithForm(noDescribeForm), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()))
	noFlowBands, _ := flow.New("noflowbands", flow.WithForm(cadastroForm()))
	badKeyForm := form.New[Cadastro]("cadastro",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome }, form.Ask("ask.inexistente")))
	badKey, _ := flow.New("badkey", flow.WithForm(badKeyForm))
	agentOnly, _ := flow.New("agentonly", flow.WithGoal(flow.Goal{Mode: flow.ModeAgent}))
	dummyTool := toolStub{name: "set_fields"}

	tests := []struct {
		name    string
		store   gobotlib.SessionStore
		opts    []gobotlib.Option
		wantErr error
	}{
		{"ok programado", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog)}, nil},
		{"sem SessionStore", nil, nil, gobotlib.ErrInvalidConfig},
		{"sem fluxos", k.Sessions, []gobotlib.Option{gobotlib.WithSubmissionSink(k.Sink)}, gobotlib.ErrNoFlow},
		{"fluxo com form sem sink", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithCatalog(k.Catalog)}, gobotlib.ErrInvalidConfig},
		{"guiado sem decider", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(guided.New())}, gobotlib.ErrInvalidConfig},
		{"campo sem faixas (guiado)", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(noBands), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(guided.New()), gobotlib.WithDecider(k.Decider)}, gobotlib.ErrInvalidConfig},
		{"campo sem describe (guiado)", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(noDescribe), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(guided.New()), gobotlib.WithDecider(k.Decider)}, gobotlib.ErrInvalidConfig},
		{"fluxo guiado sem faixas das perguntas de fluxo", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(noFlowBands), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(guided.New()), gobotlib.WithDecider(k.Decider)}, gobotlib.ErrInvalidConfig},
		{"fluxo híbrido sem faixas das perguntas de fluxo", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(noFlowBands), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(hybrid.New(programmed.New(), guided.New())), gobotlib.WithDecider(k.Decider)}, gobotlib.ErrInvalidConfig},
		{"chave inexistente no catálogo", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(badKey), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog)}, gobotlib.ErrInvalidConfig},
		{"fluxo duplicado", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good, good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog)}, gobotlib.ErrInvalidConfig},
		{"agente sem LLM", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(agent.New())}, gobotlib.ErrInvalidConfig},
		{"fluxo agente com motor programado", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(agentOnly)}, gobotlib.ErrInvalidConfig},
		{"fluxo sem form com motor programado", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(agentOnly)}, gobotlib.ErrInvalidConfig},
		{"fluxo agente com motor agente", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(agentOnly), gobotlib.WithEngine(agent.New()), gobotlib.WithLLM(k.LLM)}, nil},
		{"ferramenta com nome reservado", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithTools(dummyTool)}, gobotlib.ErrInvalidConfig},
		{"ferramenta duplicada", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithTools(toolStub{name: "x"}, toolStub{name: "x"})}, gobotlib.ErrInvalidConfig},
		{"limite de falhas inválido", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithLLMFailureLimit(0)}, gobotlib.ErrInvalidConfig},
		{"híbrido válido", k.Sessions, []gobotlib.Option{gobotlib.WithFlows(good), gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithEngine(hybrid.New(programmed.New(), guided.New())), gobotlib.WithDecider(k.Decider)}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var store gobotlib.SessionStore = tc.store
			if tc.store == nil {
				store = nil
			}
			_, err := gobotlib.New(store, tc.opts...)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, esperava %v", err, tc.wantErr)
			}
		})
	}
}

type toolStub struct{ name string }

func (s toolStub) Spec() tool.Spec { return tool.Spec{Name: s.name} }
func (s toolStub) Execute(context.Context, tool.Context, tool.Call) (tool.Result, error) {
	return tool.Result{}, nil
}

func TestProgrammedConversation(t *testing.T) {
	h, k := newHarness(t, nil)
	h.User("oi").ExpectMessage("ask.nome").ExpectState(gobotlib.StateCollecting).ExpectNoError()
	h.User("Maria Silva").ExpectMessage("ask.email").ExpectDraft("nome", "Maria Silva").ExpectFilled("nome", true)
	h.User("não é email").ExpectText("e-mail não parece válido").ExpectMessage("ask.email").ExpectFilled("email", false).ExpectDraft("email", "")
	h.User("MARIA@ex.com").ExpectMessage("ask.cidade").ExpectDraft("email", "maria@ex.com")
	sum := h.User("Campinas").ExpectState(gobotlib.StateConfirming).ExpectButton(engine.PayloadConfirm).ExpectButton(engine.PayloadEdit).ExpectButton(engine.PayloadCancel)
	sum.ExpectText("Nome: Maria Silva").ExpectText("E-mail: maria@ex.com").ExpectText("Cidade: Campinas")
	h.User("confirmar").ExpectText("Use os botões").ExpectSubmissions(0)

	done := h.Confirm().ExpectState(gobotlib.StateCompleted).ExpectSubmissions(1).ExpectEvent(gobotlib.EventFormSubmitted).ExpectText("registrados")
	if done.Result.Submission == nil {
		t.Fatal("Result.Submission deveria vir preenchido")
	}
	got := done.Result.Submission.Form.(Cadastro)
	if got != (Cadastro{Nome: "Maria Silva", Email: "maria@ex.com", Cidade: "Campinas"}) {
		t.Fatalf("form entregue = %+v", got)
	}
	if subs := k.Sink.Submissions(); len(subs) != 1 || subs[0].SessionID == "" || subs[0].FlowName != "cadastro" {
		t.Fatalf("submissões = %+v", subs)
	}
	// Depois de concluído, uma nova mensagem começa um novo atendimento.
	h.User("oi de novo").ExpectMessage("ask.nome").ExpectState(gobotlib.StateCollecting)
}

func TestEditAndCancelFlows(t *testing.T) {
	h, k := newHarness(t, nil)
	fill(h)
	h.Click(engine.PayloadEdit).ExpectText("Qual campo").ExpectButton(engine.PayloadField + "email").ExpectButton(engine.PayloadField + "nome")
	h.Click(engine.PayloadField + "email").ExpectMessage("ask.email").ExpectState(gobotlib.StateCollecting)
	h.User("novo@ex.com").ExpectState(gobotlib.StateConfirming).ExpectDraft("email", "novo@ex.com").ExpectText("novo@ex.com")
	// Cancelar com rascunho pede confirmação por botão.
	h.User("cancelar").ExpectText("Tem certeza").ExpectButton(engine.PayloadCancelYes).ExpectButton(engine.PayloadCancelNo).ExpectState(gobotlib.StateConfirming)
	h.Click(engine.PayloadCancelNo).ExpectText("continuar").ExpectState(gobotlib.StateConfirming).ExpectButton(engine.PayloadConfirm)
	h.Click(engine.PayloadCancel)
	h.User("sim").ExpectText("cancelei").ExpectState(gobotlib.StateCancelled).ExpectEvent(gobotlib.EventCancelled).ExpectSubmissions(0)
	// A sessão cancelada é mantida (idempotência) e não está ativa.
	if active, err := botOf(h).HasActiveSession(context.Background(), h.ConversationKey()); err != nil || active {
		t.Fatalf("active = %v err = %v", active, err)
	}
	_ = k
	// Cancelar sem rascunho cancela direto.
	h2, _ := newHarness(t, nil)
	h2.User("oi")
	h2.User("cancelar").ExpectText("cancelei").ExpectState(gobotlib.StateCancelled)
}

func TestMaxAttemptsOffersHuman(t *testing.T) {
	h, _ := newHarness(t, nil, gobotlib.WithMaxAttempts(2))
	h.User("oi")
	h.User("Ana")
	h.User("x").ExpectText("e-mail não parece válido")
	h.User("y").ExpectText("atendente humano").ExpectEvent(gobotlib.EventHandoff).ExpectState(gobotlib.StateCancelled)
}

func TestHelpHumanAndUnsupported(t *testing.T) {
	h, _ := newHarness(t, nil)
	h.User("oi")
	h.User("ajuda").ExpectText("cancelar").ExpectMessage("ask.nome")
	h.Send(gobotlib.Media{MediaID: "m"}).ExpectText("texto").ExpectMessage("ask.nome")
	h.User("humano").ExpectEvent(gobotlib.EventHandoff).ExpectState(gobotlib.StateCancelled)
}

func TestIdempotentReprocessing(t *testing.T) {
	h, k := newHarness(t, nil)
	h.User("oi")
	h.User("Maria")
	h.User("maria@ex.com")
	h.User("Campinas")
	h.Confirm()
	in := h.LastInbound()
	before, _, _ := k.Sessions.Get(context.Background(), h.ConversationKey())
	logLen := len(k.Log.Entries(h.ConversationKey()))

	again := h.Resend(in).ExpectNoError().ExpectEvent(gobotlib.EventReplayed).ExpectText("registrados").ExpectSubmissions(1)
	if again.Result.Submission != nil {
		t.Fatal("o reprocessamento não deve devolver Submission de novo")
	}
	after, _, _ := k.Sessions.Get(context.Background(), h.ConversationKey())
	if after.Version != before.Version || len(k.Log.Entries(h.ConversationKey())) != logLen || k.Sink.Calls() != 1 {
		t.Fatalf("reprocessamento teve efeitos: versão %d→%d, log %d→%d, sink calls %d", before.Version, after.Version, logLen, len(k.Log.Entries(h.ConversationKey())), k.Sink.Calls())
	}
}

func TestHandleBatchIsOneTurn(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := newBot(t, k, nil)
	ctx := context.Background()
	mk := func(id, text string) gobotlib.InboundMessage {
		return gobotlib.InboundMessage{ID: id, Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: text}}
	}
	if _, err := bot.Handle(ctx, mk("m0", "oi")); err != nil {
		t.Fatal(err)
	}
	batch := []gobotlib.InboundMessage{mk("m1", "Maria"), mk("m2", "Silva")}
	res, err := bot.HandleBatch(ctx, batch)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Messages) != 1 || !strings.Contains(res.Messages[0].Body.Plain(), "e-mail") {
		t.Fatalf("um único turno: %+v", res.Messages)
	}
	s, _, _ := k.Sessions.Get(ctx, "test:a:u")
	if v, _ := cadastroForm().FieldValue(s.Draft, "nome"); v != "Maria\nSilva" {
		t.Fatalf("texto combinado na ordem de chegada: %q", v)
	}
	if s.LastMessageID != "m2" || s.Version != 2 {
		t.Fatalf("LastMessageID=%q Version=%d", s.LastMessageID, s.Version)
	}
	// Reprocessar o mesmo lote devolve as mesmas respostas.
	again, err := bot.HandleBatch(ctx, batch)
	if err != nil || len(again.Messages) != 1 || again.Messages[0].ID != res.Messages[0].ID {
		t.Fatalf("again = %+v err=%v", again, err)
	}
	// Reprocessar só a última mensagem do lote também.
	again, _ = bot.Handle(ctx, batch[1])
	if again.Messages[0].ID != res.Messages[0].ID {
		t.Fatal("a idempotência usa a última mensagem do lote")
	}
	// Erros de entrada.
	if _, err := bot.HandleBatch(ctx, nil); !errors.Is(err, gobotlib.ErrEmptyBatch) {
		t.Fatalf("lote vazio: %v", err)
	}
	other := mk("x", "a")
	other.From.ID = "outro"
	if _, err := bot.HandleBatch(ctx, []gobotlib.InboundMessage{mk("y", "b"), other}); !errors.Is(err, gobotlib.ErrMixedConversations) {
		t.Fatalf("conversas misturadas: %v", err)
	}
	if _, err := bot.Handle(ctx, gobotlib.InboundMessage{Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}}); !errors.Is(err, gobotlib.ErrInvalidMessage) {
		t.Fatalf("sem ID: %v", err)
	}
}

func TestBatchButtonWinsOverText(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := newBot(t, k, nil)
	ctx := context.Background()
	base := gobotlib.InboundMessage{Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}}
	in := func(id string, c gobotlib.Content) gobotlib.InboundMessage {
		m := base
		m.ID, m.Content = id, c
		return m
	}
	_, _ = bot.Handle(ctx, in("m0", gobotlib.Text{Body: "oi"}))
	_, _ = bot.Handle(ctx, in("m1", gobotlib.Text{Body: "Maria"}))
	_, _ = bot.Handle(ctx, in("m2", gobotlib.Text{Body: "maria@ex.com"}))
	_, _ = bot.Handle(ctx, in("m3", gobotlib.Text{Body: "Campinas"}))
	res, err := bot.HandleBatch(ctx, []gobotlib.InboundMessage{in("m4", gobotlib.Text{Body: "texto solto"}), in("m5", gobotlib.ButtonReply{ID: engine.PayloadConfirm})})
	if err != nil || res.Submission == nil {
		t.Fatalf("o botão no fim do lote deve confirmar: %+v %v", res, err)
	}
}

func TestVersionConflict(t *testing.T) {
	k := gobotlibtest.NewKit()
	store := &conflictStore{SessionStore: k.Sessions}
	setCatalog(k)
	bot, err := gobotlib.New(store, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)))...)
	if err != nil {
		t.Fatal(err)
	}
	in := gobotlib.InboundMessage{ID: "m1", Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: "oi"}}
	store.conflict.Store(true)
	res, err := bot.Handle(context.Background(), in)
	if !errors.Is(err, gobotlib.ErrVersionConflict) || !gobotlib.IsRetryable(err) || len(res.Messages) != 0 {
		t.Fatalf("err = %v res = %+v", err, res)
	}
	// Sem a sessão salva, o reprocessamento refaz o turno normalmente.
	store.conflict.Store(false)
	if res, err := bot.Handle(context.Background(), in); err != nil || len(res.Messages) != 1 {
		t.Fatalf("retry: %+v %v", res, err)
	}
}

type conflictStore struct {
	gobotlib.SessionStore
	conflict atomicBool
}

type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (a *atomicBool) Store(v bool) { a.mu.Lock(); a.v = v; a.mu.Unlock() }
func (a *atomicBool) Load() bool   { a.mu.Lock(); defer a.mu.Unlock(); return a.v }

func (s *conflictStore) Save(ctx context.Context, sess *gobotlib.Session, ttl time.Duration) error {
	if s.conflict.Load() {
		return gobotlib.ErrVersionConflict
	}
	return s.SessionStore.Save(ctx, sess, ttl)
}

func TestSubmissionSinkReceivesSameSessionIDTwice(t *testing.T) {
	k := gobotlibtest.NewKit()
	store := &conflictStore{SessionStore: k.Sessions}
	bot := newBotWithStore(t, k, store)
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(cadastroFlow(t)))
	fill(h)
	// A gravação da sessão falha depois do Submit (queda entre os passos 1 e 2 da seção 9.3).
	store.conflict.Store(true)
	tr := h.Send(gobotlib.ButtonReply{ID: engine.PayloadConfirm})
	if tr.Err == nil || len(k.Sink.Submissions()) != 1 {
		t.Fatalf("err = %v, submissões = %d", tr.Err, len(k.Sink.Submissions()))
	}
	// Reprocessar a confirmação entrega o mesmo SessionID de novo; o sink trata como já gravado.
	store.conflict.Store(false)
	in := h.LastInbound()
	in.Content = gobotlib.ButtonReply{ID: engine.PayloadConfirm}
	res, err := bot.Handle(context.Background(), in)
	if err != nil || res.Submission == nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if len(k.Sink.Submissions()) != 1 || k.Sink.Calls() != 2 {
		t.Fatalf("submissões=%d chamadas=%d (esperava 1 gravada em 2 chamadas)", len(k.Sink.Submissions()), k.Sink.Calls())
	}
}

func newBotWithStore(t *testing.T, k *gobotlibtest.Kit, store gobotlib.SessionStore) *gobotlib.Bot {
	t.Helper()
	setCatalog(k)
	bot, err := gobotlib.New(store, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)))...)
	if err != nil {
		t.Fatal(err)
	}
	return bot
}

func TestSinkFailureIsReturnedAndNothingSaved(t *testing.T) {
	h, k := newHarness(t, nil)
	fill(h)
	k.Sink.FailNext(1, nil)
	tr := h.Send(gobotlib.ButtonReply{ID: engine.PayloadConfirm})
	if !errors.Is(tr.Err, gobotlibtest.ErrInjected) {
		t.Fatalf("err = %v", tr.Err)
	}
	h.Confirm().ExpectSubmissions(1).ExpectState(gobotlib.StateCompleted)
}

func TestSubmitOnlyByConfirmPayload(t *testing.T) {
	k := gobotlibtest.NewKit()
	rogue := engineFunc(func(_ context.Context, env *engine.Env, s *gobotlib.Session, in gobotlib.InboundMessage) (engine.StepResult, error) {
		return engine.StepResult{Submit: true}, nil
	})
	setCatalog(k)
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)), gobotlib.WithEngine(rogue))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	h.User("oi").ExpectSubmissions(0).ExpectReplies(1)
	h.User("confirmo").ExpectSubmissions(0).ExpectReplies(1)
	h.Click(engine.PayloadConfirm).ExpectSubmissions(0) // sessão não está em confirming
}

type engineFunc func(context.Context, *engine.Env, *gobotlib.Session, gobotlib.InboundMessage) (engine.StepResult, error)

func (f engineFunc) Step(ctx context.Context, env *engine.Env, s *gobotlib.Session, in gobotlib.InboundMessage) (engine.StepResult, error) {
	return f(ctx, env, s, in)
}

func TestEveryTurnProducesAReply(t *testing.T) {
	k := gobotlibtest.NewKit()
	silent := engineFunc(func(context.Context, *engine.Env, *gobotlib.Session, gobotlib.InboundMessage) (engine.StepResult, error) {
		return engine.StepResult{}, nil
	})
	setCatalog(k)
	bot, _ := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)), gobotlib.WithEngine(silent))...)
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	h.User("oi").ExpectReplies(1)
}

func TestEngineErrorIsReturned(t *testing.T) {
	k := gobotlibtest.NewKit()
	boom := errors.New("boom")
	bad := engineFunc(func(context.Context, *engine.Env, *gobotlib.Session, gobotlib.InboundMessage) (engine.StepResult, error) {
		return engine.StepResult{}, boom
	})
	setCatalog(k)
	bot, _ := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)), gobotlib.WithEngine(bad))...)
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	if tr := h.TryUser("oi"); !errors.Is(tr.Err, boom) {
		t.Fatalf("err = %v", tr.Err)
	}
	if _, ok, _ := k.Sessions.Get(context.Background(), h.ConversationKey()); ok {
		t.Fatal("sessão não deve ser salva quando o motor falha")
	}
}

func TestLogAndHistoryFailuresDoNotBlockReply(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	hook := func(_ context.Context, e gobotlib.Event) { mu.Lock(); seen = append(seen, e.Name); mu.Unlock() }
	h, k := newHarness(t, nil, gobotlib.WithHooks(hook))
	k.Log.FailNext(100, nil)
	k.History.FailNext(100, nil)
	tr := h.User("oi").ExpectMessage("ask.nome").ExpectNoError().ExpectEvent(gobotlib.EventLogFailed).ExpectEvent(gobotlib.EventHistoryFailed)
	_ = tr
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(seen, gobotlib.EventLogFailed) || !slices.Contains(seen, gobotlib.EventHistoryFailed) || !slices.Contains(seen, gobotlib.EventFlowStarted) {
		t.Fatalf("hooks = %v", seen)
	}
}

func TestLogAndHistoryAreRecorded(t *testing.T) {
	h, k := newHarness(t, nil)
	h.User("oi")
	h.User("Maria")
	key := h.ConversationKey()
	entries := k.Log.Entries(key)
	if len(entries) != 4 {
		t.Fatalf("log = %d entradas", len(entries))
	}
	want := []gobotlib.Direction{gobotlib.DirectionIn, gobotlib.DirectionOut, gobotlib.DirectionIn, gobotlib.DirectionOut}
	for i, e := range entries {
		if e.Direction != want[i] || e.Text == "" {
			t.Fatalf("entrada %d = %+v", i, e)
		}
	}
	if !strings.HasSuffix(entries[1].ID, ":0") || entries[1].Outbound == nil || entries[0].Inbound == nil {
		t.Fatalf("IDs/conteúdo: %+v %+v", entries[0], entries[1])
	}
	recent, _ := k.History.Recent(context.Background(), key, 2)
	if len(recent) != 2 || recent[1].ID != entries[3].ID {
		t.Fatalf("recent = %+v", recent)
	}
}

func TestHasActiveSessionAndTTL(t *testing.T) {
	h, k := newHarness(t, nil, gobotlib.WithSessionTTL(10*time.Minute))
	bot := botOf(h)
	ctx := context.Background()
	key := h.ConversationKey()
	check := func(want bool) {
		t.Helper()
		got, err := bot.HasActiveSession(ctx, key)
		if err != nil || got != want {
			t.Fatalf("HasActiveSession = %v, %v; esperava %v", got, err, want)
		}
	}
	check(false)
	h.User("oi")
	check(true)
	k.Clock.Advance(9 * time.Minute)
	check(true)
	k.Clock.Advance(2 * time.Minute) // TTL vencido
	check(false)
	h.User("de novo").ExpectMessage("ask.nome").ExpectEvent(gobotlib.EventFlowStarted)
	k.Sessions.FailNext(1, nil)
	if _, err := bot.HasActiveSession(ctx, key); !errors.Is(err, gobotlibtest.ErrInjected) {
		t.Fatalf("err = %v", err)
	}
}

func TestNoFlowAndTriggers(t *testing.T) {
	k := gobotlibtest.NewKit()
	setCatalog(k)
	only, _ := flow.New("so-cadastro", flow.WithForm(cadastroForm()), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()), flow.WithTrigger(flow.Keyword("cadastro")))
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(only))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	h.User("bom dia").ExpectText("Não consegui iniciar").ExpectReplies(1)
	h.User("quero fazer um cadastro").ExpectMessage("ask.nome").ExpectEvent(gobotlib.EventFlowStarted)
}

func TestClosedSessionButtonClick(t *testing.T) {
	h, _ := newHarness(t, nil)
	fill(h)
	h.Confirm()
	h.Confirm().ExpectText("já foi encerrado").ExpectSubmissions(1).ExpectState(gobotlib.StateCompleted)
}

func TestGreetingFlow(t *testing.T) {
	k := gobotlibtest.NewKit()
	setCatalog(k)
	k.Catalog.Set("greet", "Olá! Vamos ao cadastro.")
	fl, _ := flow.New("c", flow.WithForm(cadastroForm()), flow.WithGreeting("greet"))
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(fl))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	h.User("oi").ExpectMessage("greet").ExpectMessage("ask.nome").ExpectReplies(2)
}

func TestUnknownMessageKeyDegrades(t *testing.T) {
	k := gobotlibtest.NewKit()
	setCatalog(k)
	weird := engineFunc(func(context.Context, *engine.Env, *gobotlib.Session, gobotlib.InboundMessage) (engine.StepResult, error) {
		return engine.StepResult{Messages: []message.Message{{Key: "nao.existe"}}}, nil
	})
	bot, _ := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)), gobotlib.WithEngine(weird))...)
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	h.User("oi").ExpectText("Não entendi")
}

var _ = decision.QRoute
var _ = domain.ErrNoFlow

func TestEngineCannotCompleteWithoutConfirmation(t *testing.T) {
	k := gobotlibtest.NewKit()
	setCatalog(k)
	sneaky := engineFunc(func(_ context.Context, _ *engine.Env, s *gobotlib.Session, _ gobotlib.InboundMessage) (engine.StepResult, error) {
		s.State = gobotlib.StateCompleted
		return engine.StepResult{Messages: []message.Message{message.Free("pronto")}}, nil
	})
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)), gobotlib.WithEngine(sneaky))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	tr := h.TryUser("oi")
	if !errors.Is(tr.Err, gobotlib.ErrInvalidConfig) || len(tr.Result.Messages) != 0 {
		t.Fatalf("err = %v, respostas = %v", tr.Err, tr.Texts())
	}
	if _, ok, _ := k.Sessions.Get(context.Background(), h.ConversationKey()); ok {
		t.Fatal("a sessão inconsistente não pode ser salva")
	}
	if k.Sink.Calls() != 0 {
		t.Fatal("nada é enviado")
	}
}

func TestPanickingHookDoesNotBreakTheTurn(t *testing.T) {
	calls := 0
	h, k := newHarness(t, nil, gobotlib.WithHooks(func(context.Context, gobotlib.Event) { calls++; panic("hook quebrado") }, func(context.Context, gobotlib.Event) { calls += 100 }))
	h.User("oi").ExpectMessage("ask.nome").ExpectNoError()
	if calls < 101 {
		t.Fatalf("os demais hooks continuam sendo chamados: %d", calls)
	}
	if s, ok, _ := k.Sessions.Get(context.Background(), h.ConversationKey()); !ok || !s.Active() {
		t.Fatal("o turno foi salvo")
	}
}
