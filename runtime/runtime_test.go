package runtime_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/runtime"
)

type rig struct {
	k    *gobotlibtest.Kit
	bot  *gobotlib.Bot
	proc *runtime.Processor
}

func newRig(t *testing.T, opts ...runtime.ProcessorOption) *rig {
	t.Helper()
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	return &rig{k: k, bot: bot, proc: newProc(t, k, bot, opts...)}
}

func newProc(t *testing.T, k *gobotlibtest.Kit, h runtime.BatchHandler, opts ...runtime.ProcessorOption) *runtime.Processor {
	t.Helper()
	p, err := runtime.NewProcessor(h, k.In, k.Out, k.Locker, k.Buffer, append([]runtime.ProcessorOption{runtime.WithClock(k.Clock)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func inbound(k *gobotlibtest.Kit, id, user, text string) gobotlib.InboundMessage {
	return gobotlib.InboundMessage{ID: id, Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: user}, Timestamp: k.Clock.Now(), Content: gobotlib.Text{Body: text}}
}

func (r *rig) ingest(t *testing.T, id, user, text string) {
	t.Helper()
	in := inbound(r.k, id, user, text)
	if err := r.proc.Ingest(context.Background(), runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in, ReceivedAt: r.k.Clock.Now()}); err != nil {
		t.Fatal(err)
	}
}

func (r *rig) due(t *testing.T, user string) time.Duration {
	t.Helper()
	p, ok, err := r.k.Buffer.Pending(context.Background(), "test:a:"+user)
	if err != nil || !ok {
		t.Fatalf("sem lote pendente: ok=%v err=%v", ok, err)
	}
	return p.DueAt.Sub(gobotlibtest.Epoch())
}

func (r *rig) process(t *testing.T) int {
	t.Helper()
	n, err := r.proc.ProcessDue(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (r *rig) startSession(t *testing.T, user string) {
	t.Helper()
	if _, err := r.bot.Handle(context.Background(), inbound(r.k, "s-"+user, user, "oi")); err != nil {
		t.Fatal(err)
	}
}

func TestDebounceExamples(t *testing.T) {
	s := time.Second
	tests := []struct {
		name    string
		session bool
		at      []time.Duration // chegada de cada mensagem
		want    time.Duration   // vencimento do lote
	}{
		{"sem sessão, uma mensagem: 5s", false, []time.Duration{0}, 5 * s},
		{"com sessão, uma mensagem: 2s", true, []time.Duration{0}, 2 * s},
		{"sem sessão, t=0 e t=4: max(5, 4+2) = 6s (nunca 5+2)", false, []time.Duration{0, 4 * s}, 6 * s},
		{"sem sessão, t=0 e t=1: a segunda não antecipa nem soma: 5s", false, []time.Duration{0, 1 * s}, 5 * s},
		{"com sessão, t=0 e t=1: 3s", true, []time.Duration{0, 1 * s}, 3 * s},
		{"sem sessão, rajada t=0,4,8: cada nova estende só até chegada+2s", false, []time.Duration{0, 4 * s, 8 * s}, 10 * s},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			if tc.session {
				r.startSession(t, "u")
			}
			base := r.k.Clock.Now()
			for i, at := range tc.at {
				r.k.Clock.Set(base.Add(at))
				r.ingest(t, "m"+string(rune('a'+i)), "u", "x")
			}
			if got := r.due(t, "u") - (r.k.Clock.Now().Sub(base) - tc.at[len(tc.at)-1]); got != tc.want {
				t.Fatalf("vencimento = %v, esperava %v", got, tc.want)
			}
		})
	}
}

func TestDebounceExpiredSessionUsesLongWindow(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil, gobotlib.WithSessionTTL(10*time.Minute))
	r := &rig{k: k, bot: bot, proc: newProc(t, k, bot)}
	r.startSession(t, "u")
	k.Clock.Advance(11 * time.Minute) // sessão expirou
	now := k.Clock.Now()
	r.ingest(t, "m1", "u", "oi")
	p, _, _ := k.Buffer.Pending(context.Background(), "test:a:u")
	if p.DueAt.Sub(now) != 5*time.Second {
		t.Fatalf("sessão expirada usa a janela de 5s: %v", p.DueAt.Sub(now))
	}
}

type flakyHandler struct {
	runtime.BatchHandler
	activeErr error
}

func (f flakyHandler) HasActiveSession(context.Context, string) (bool, error) {
	return false, f.activeErr
}

func TestDebounceHasActiveSessionFailureUsesShortWindow(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	r := &rig{k: k, bot: bot, proc: newProc(t, k, flakyHandler{BatchHandler: bot, activeErr: errors.New("redis fora")})}
	r.ingest(t, "m1", "u", "oi")
	if got := r.due(t, "u"); got != 2*time.Second {
		t.Fatalf("falha na consulta: janela curta de 2s, veio %v", got)
	}
}

func TestDebounceCeiling(t *testing.T) {
	r := newRig(t, runtime.WithDebounceMax(8*time.Second))
	r.startSession(t, "u")
	base := r.k.Clock.Now()
	for i := 0; i < 6; i++ {
		r.k.Clock.Set(base.Add(time.Duration(i) * 2 * time.Second))
		r.ingest(t, "m"+string(rune('a'+i)), "u", "x")
	}
	// Chegadas a cada 2s empurrariam o vencimento para 12s; o teto fixa em 8s desde a primeira.
	if got := r.due(t, "u"); got != 8*time.Second {
		t.Fatalf("vencimento = %v, esperava o teto de 8s", got)
	}
}

func TestBatchIsProcessedAsOneTurnAndRepliesPublished(t *testing.T) {
	r := newRig(t)
	r.startSession(t, "u")
	r.ingest(t, "m1", "u", "Maria")
	r.k.Clock.Advance(time.Second)
	r.ingest(t, "m2", "u", "Silva")
	if r.process(t) != 0 {
		t.Fatal("ainda não venceu")
	}
	r.k.Clock.Advance(3 * time.Second)
	if r.process(t) != 1 {
		t.Fatal("o lote deveria ter sido processado")
	}
	out := r.k.Out.PopAll()
	if len(out) != 1 || out[0].Kind != runtime.KindOutbound || out[0].Outbound == nil {
		t.Fatalf("uma resposta para o lote inteiro: %+v", out)
	}
	if r.k.Buffer.Processing("test:a:u") != 0 {
		t.Fatal("lote deveria ter sido confirmado (Ack)")
	}
	if r.k.Locker.Held("test:a:u") {
		t.Fatal("o lock deve ser liberado")
	}
}

func TestHandlerFailureRestoresBatchAndReprocessesIdempotently(t *testing.T) {
	r := newRig(t)
	r.startSession(t, "u")
	r.ingest(t, "m1", "u", "Maria")
	r.k.Clock.Advance(3 * time.Second)
	r.k.Sessions.FailNext(1, errors.New("store fora"))
	if _, err := r.proc.ProcessDue(context.Background()); err == nil {
		t.Fatal("o erro do Bot deve subir")
	}
	if len(r.k.Out.PopAll()) != 0 {
		t.Fatal("nada publicado na falha")
	}
	// O lote voltou ao buffer, já vencido.
	if r.process(t) != 1 {
		t.Fatal("o lote deveria ser reprocessado")
	}
	if got := r.k.Out.PopAll(); len(got) != 1 {
		t.Fatalf("respostas = %d", len(got))
	}
	// Reprocessar o mesmo lote devolve as mesmas respostas, sem efeitos novos.
	s1, _, _ := r.k.Sessions.Get(context.Background(), "test:a:u")
	in := inbound(r.k, "m1", "u", "Maria")
	if _, err := r.bot.HandleBatch(context.Background(), []gobotlib.InboundMessage{in}); err != nil {
		t.Fatal(err)
	}
	s2, _, _ := r.k.Sessions.Get(context.Background(), "test:a:u")
	if s1.Version != s2.Version {
		t.Fatal("reprocessamento não pode alterar a sessão")
	}
}

type failingHandler struct{ runtime.BatchHandler }

func (failingHandler) HandleBatch(context.Context, []gobotlib.InboundMessage) (gobotlib.Result, error) {
	return gobotlib.Result{}, errors.New("sempre falha")
}

func TestPoisonBatchIsDroppedAfterRepeatedFailures(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	r := &rig{k: k, bot: bot, proc: newProc(t, k, failingHandler{bot}, runtime.WithMaxBatchFailures(2))}
	r.ingest(t, "m1", "u", "x")
	k.Clock.Advance(10 * time.Second)
	for i := 0; i < 2; i++ {
		if _, err := r.proc.ProcessDue(context.Background()); err == nil {
			t.Fatal("deveria falhar")
		}
	}
	if _, ok, _ := k.Buffer.Pending(context.Background(), "test:a:u"); ok || k.Buffer.Processing("test:a:u") != 0 {
		t.Fatal("o lote venenoso deveria ter sido descartado")
	}
}

type slowHandler struct {
	runtime.BatchHandler
	clock *gobotlibtest.FakeClock
	by    time.Duration
}

func (s slowHandler) HandleBatch(ctx context.Context, ins []gobotlib.InboundMessage) (gobotlib.Result, error) {
	res, err := s.BatchHandler.HandleBatch(ctx, ins)
	s.clock.Advance(s.by) // o processamento passou do TTL do lock
	return res, err
}

func TestExpiredLockDoesNotPublish(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	p := newProc(t, k, slowHandler{BatchHandler: bot, clock: k.Clock, by: time.Minute}, runtime.WithLockTTL(30*time.Second))
	r := &rig{k: k, bot: bot, proc: p}
	r.ingest(t, "m1", "u", "oi")
	k.Clock.Advance(10 * time.Second)
	_, err := p.ProcessDue(context.Background())
	if !errors.Is(err, gobotlib.ErrLockLost) || !gobotlib.IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
	if len(k.Out.PopAll()) != 0 {
		t.Fatal("com o lock expirado, nada é publicado")
	}
	// Reprocessar é idempotente e agora publica.
	r.proc = newProc(t, k, bot)
	if r.process(t) != 1 || len(k.Out.PopAll()) != 1 {
		t.Fatal("o lote restaurado deveria ser reprocessado e publicado")
	}
}

func TestLockedConversationIsSkipped(t *testing.T) {
	r := newRig(t)
	r.startSession(t, "u")
	r.ingest(t, "m1", "u", "Maria")
	r.k.Clock.Advance(3 * time.Second)
	unlock, ok, _ := r.k.Locker.TryLock(context.Background(), "test:a:u", time.Minute) // outra instância
	if !ok {
		t.Fatal("lock")
	}
	if r.process(t) != 0 {
		t.Fatal("conversa travada por outro processador não é processada")
	}
	_ = unlock(context.Background())
	if r.process(t) != 1 {
		t.Fatal("liberada, é processada")
	}
}

// blockingHandler segura o HandleBatch até ser liberado, para provar a exclusão
// mútua sem depender de tempo.
type blockingHandler struct {
	runtime.BatchHandler
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (b *blockingHandler) HandleBatch(ctx context.Context, ins []gobotlib.InboundMessage) (gobotlib.Result, error) {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	b.entered <- struct{}{}
	<-b.release
	return b.BatchHandler.HandleBatch(ctx, ins)
}

func TestTwoProcessorsNeverRunTheSameConversationConcurrently(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	probe := &blockingHandler{BatchHandler: bot, entered: make(chan struct{}, 4), release: make(chan struct{})}
	p1, p2 := newProc(t, k, probe, runtime.WithLockTTL(time.Hour)), newProc(t, k, probe, runtime.WithLockTTL(time.Hour))
	r := &rig{k: k, bot: bot, proc: p1}
	for i := 0; i < 5; i++ {
		r.ingest(t, "m"+string(rune('a'+i)), "u", "x")
	}
	k.Clock.Advance(time.Minute)

	done := make(chan int, 1)
	go func() { n, _ := p1.ProcessDue(context.Background()); done <- n }()
	<-probe.entered // p1 está dentro do HandleBatch, segurando o lock da conversa
	if !k.Locker.Held("test:a:u") {
		t.Fatal("o lock da conversa deveria estar tomado")
	}
	// Chegam mais mensagens e o outro Processor tenta a mesma conversa.
	r.ingest(t, "m-novo", "u", "y")
	k.Clock.Advance(time.Minute)
	if n, err := p2.ProcessDue(context.Background()); err != nil || n != 0 {
		t.Fatalf("p2 não pode processar a conversa travada: n=%d err=%v", n, err)
	}
	close(probe.release)
	if n := <-done; n != 1 {
		t.Fatalf("p1 deveria concluir o lote: %d", n)
	}
	if k.Locker.Held("test:a:u") {
		t.Fatal("lock liberado ao fim")
	}
	// As mensagens que chegaram durante o processamento seguem na ordem, em outro turno.
	if n, err := p2.ProcessDue(context.Background()); err != nil || n != 1 {
		t.Fatalf("segundo lote: n=%d err=%v", n, err)
	}
	if probe.calls != 2 {
		t.Fatalf("HandleBatch chamado %d vezes, esperava 2 (um lote cada, nunca juntos)", probe.calls)
	}
}

func TestIngestRejectsInvalidAndPropagatesBufferErrors(t *testing.T) {
	r := newRig(t)
	if err := r.proc.Ingest(context.Background(), runtime.Envelope{Kind: runtime.KindOutbound}); err != nil {
		t.Fatalf("envelope envenenado é descartado sem erro: %v", err)
	}
	r.k.Buffer.FailNext(1, nil)
	in := inbound(r.k, "m1", "u", "x")
	if err := r.proc.Ingest(context.Background(), runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in}); err == nil {
		t.Fatal("erro do Buffer deve causar reentrega")
	}
	// ReceivedAt vazio é preenchido.
	if err := r.proc.Ingest(context.Background(), runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in}); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := r.k.Buffer.Pending(context.Background(), "test:a:u"); p.FirstAt.IsZero() {
		t.Fatal("FirstAt deveria ter sido preenchido")
	}
}

func TestNewProcessorValidation(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	cases := map[string]func() (*runtime.Processor, error){
		"sem bot":    func() (*runtime.Processor, error) { return runtime.NewProcessor(nil, k.In, k.Out, k.Locker, k.Buffer) },
		"sem fila":   func() (*runtime.Processor, error) { return runtime.NewProcessor(bot, nil, k.Out, k.Locker, k.Buffer) },
		"sem saída":  func() (*runtime.Processor, error) { return runtime.NewProcessor(bot, k.In, nil, k.Locker, k.Buffer) },
		"sem lock":   func() (*runtime.Processor, error) { return runtime.NewProcessor(bot, k.In, k.Out, nil, k.Buffer) },
		"sem buffer": func() (*runtime.Processor, error) { return runtime.NewProcessor(bot, k.In, k.Out, k.Locker, nil) },
		"debounce inválido": func() (*runtime.Processor, error) {
			return runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithDebounce(0, time.Second))
		},
		"teto menor que a janela": func() (*runtime.Processor, error) {
			return runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithDebounceMax(time.Second))
		},
		"lock TTL inválido": func() (*runtime.Processor, error) {
			return runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithLockTTL(0))
		},
	}
	for name, fn := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := fn(); !errors.Is(err, gobotlib.ErrInvalidConfig) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	if _, err := runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithPollInterval(time.Second), runtime.WithBatchLimit(5), runtime.WithMaxBatchFailures(3), runtime.WithLogger(nil)); err != nil {
		t.Fatal(err)
	}
}

func TestIngressPublishesUniqueAndPropagatesMeta(t *testing.T) {
	q := gobotlibtest.NewQueue()
	ing, err := runtime.NewIngress(q)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.NewIngress(nil); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Fatal("Ingress exige fila")
	}
	k := gobotlibtest.NewKit()
	in := inbound(k, "m1", "u", "oi")
	ctx := runtime.WithMeta(context.Background(), map[string]string{"traceparent": "abc"})
	for i := 0; i < 2; i++ { // reentrega do provedor
		if err := ing.Submit(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	got := q.PopAll()
	if len(got) != 1 || got[0].Meta["traceparent"] != "abc" || got[0].Inbound.ID != "m1" {
		t.Fatalf("fila = %+v", got)
	}
	if err := ing.Submit(ctx, gobotlib.InboundMessage{}); !errors.Is(err, gobotlib.ErrInvalidMessage) {
		t.Fatalf("sem ID: %v", err)
	}
	q.FailNext(1, nil)
	if err := ing.Submit(ctx, inbound(k, "m2", "u", "x")); err == nil {
		t.Fatal("erro de PublishUnique deve subir (o webhook responde 5xx)")
	}
	var _ gobotlib.Inbox = ing
}

func TestEnvelopeCodec(t *testing.T) {
	k := gobotlibtest.NewKit()
	in := inbound(k, "m1", "u", "oi")
	b, err := runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in, Meta: map[string]string{"a": "b"}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := runtime.DecodeEnvelope(b)
	if err != nil || got.Inbound.ID != "m1" || got.Meta["a"] != "b" {
		t.Fatalf("got=%+v err=%v", got, err)
	}
	if _, err := runtime.DecodeEnvelope([]byte("nope")); err == nil {
		t.Fatal("JSON inválido")
	}
	if _, err := runtime.DecodeEnvelope([]byte(`{"kind":"outra"}`)); err == nil {
		t.Fatal("kind desconhecido")
	}
	if runtime.MetaFrom(context.Background()) != nil {
		t.Fatal("sem meta")
	}
}

func TestRunEndToEndWithCancel(t *testing.T) {
	r := newRig(t, runtime.WithPollInterval(time.Second))
	ing, _ := runtime.NewIngress(r.k.In)
	r.startSession(t, "u")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- r.proc.Run(ctx) }()
	if err := ing.Submit(ctx, inbound(r.k, "m1", "u", "Maria")); err != nil {
		t.Fatal(err)
	}
	r.k.Buffer.WaitPending("test:a:u") // o Consume entregou ao Ingest
	r.k.Clock.BlockUntil(1)            // o laço do Run está esperando o próximo ciclo
	r.k.Clock.Advance(5 * time.Second) // vence o debounce e dispara o ciclo
	r.k.Out.WaitLen(1)                 // a resposta foi publicada
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestHarnessUserViaProcessor(t *testing.T) {
	r := newRig(t)
	h := gobotlibtest.NewHarness(t, r.bot, gobotlibtest.WithKit(r.k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t)))
	h.UserVia(r.proc, "oi")
	h.Advance(time.Second).ExpectNoReply()
	h.Advance(5 * time.Second).ExpectMessage("ask.nome")
}
