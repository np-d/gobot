package gobotlib_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine/agent"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/runtime"
	"github.com/np-d/gobotlib/telemetry"
)

func tracedHarness(t *testing.T, eng gobotlib.Option) (*gobotlibtest.Harness, *gobotlibtest.Kit, *gobotlibtest.Tracer) {
	t.Helper()
	tr := gobotlibtest.NewTracer()
	k := gobotlibtest.NewKit()
	k.UseCadastroCatalog()
	opts := append(k.Options(), gobotlib.WithFlows(gobotlibtest.CadastroFlow(t)), gobotlib.WithTracer(tr))
	if eng != nil {
		opts = append(opts, eng)
	}
	bot, err := gobotlib.New(k.Sessions, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t))), k, tr
}

func TestTurnSpanTree(t *testing.T) {
	h, _, tr := tracedHarness(t, nil)
	h.User("oi")
	h.User("Maria")
	h.User("m@ex.com")
	h.User("Campinas")
	h.Confirm()
	root := tr.Named("gobotlib.handle")
	if len(root) != 5 {
		t.Fatalf("um span raiz por turno: %d", len(root))
	}
	last := root[4]
	if last.Attr("submitted") != true || !last.Ended {
		t.Fatalf("attrs = %+v", last.Attrs)
	}
	for _, name := range []string{"session.get", "engine.step", "session.save", "submission.submit"} {
		spans := tr.Named(name)
		if len(spans) == 0 {
			t.Fatalf("faltou o span %q", name)
		}
		for _, s := range spans {
			if s.ParentID == "" {
				t.Fatalf("%q deveria ser filho do turno", name)
			}
		}
	}
	for _, s := range tr.Spans() {
		if !s.Ended {
			t.Fatalf("span %q não foi encerrado", s.Name)
		}
	}
	if ev := last.Events; len(ev) == 0 {
		t.Fatal("eventos de domínio viram eventos do span")
	}
}

func TestSpansForDecisionLLMAndTools(t *testing.T) {
	h, k, tr := tracedHarness(t, gobotlib.WithEngine(agent.New()))
	k.Decisions.On("confirma_nome").Yes(0.97)
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria"}}`).ThenText("ok")
	h.User("Maria")
	if len(tr.Named("llm.next")) != 2 || len(tr.Named("tool.call")) != 1 || len(tr.Named("decision.ask")) != 1 {
		t.Fatalf("spans: llm=%d tool=%d decision=%d", len(tr.Named("llm.next")), len(tr.Named("tool.call")), len(tr.Named("decision.ask")))
	}
	if tr.Named("decision.ask")[0].Attr("decision.role") != "verifier" {
		t.Fatal("o span de decisão carrega o papel")
	}
	k.LLM.ThenError(errors.New("llm fora"))
	h.User("x")
	if got := tr.Named("llm.next"); len(got[len(got)-1].Errors) != 1 {
		t.Fatal("erro do LLM registrado no span")
	}
}

func TestProductionModeNeverExposesUserData(t *testing.T) {
	secrets := []string{"Maria Silva", "m@secreto.com", "529.982.247-25", "Campinas"}
	h, k, tr := tracedHarness(t, gobotlib.WithEngine(agent.New()))
	for _, f := range []string{"nome", "email", "cidade"} {
		k.Decisions.On("confirma_" + f).Yes(0.97)
	}
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria Silva","email":"m@secreto.com"}}`).ThenTool("reply", `{"text":"Anotei Maria Silva"}`)
	h.User("Maria Silva, m@secreto.com")
	k.LLM.ThenText("ok")
	h.User("Campinas")
	// Modo produção: só atributos Always.
	for _, a := range tr.AttrsUpTo(telemetry.Always) {
		for _, s := range secrets {
			if strings.Contains(strings.ToLower(asString(a.Value)), strings.ToLower(s)) {
				t.Fatalf("o atributo %q vazou dado do usuário (%q): %v", a.Key, s, a.Value)
			}
		}
	}
	// Controle: o dado existe, mas só em atributos Sensitive (o teste não é vácuo).
	found := false
	for _, a := range tr.AttrsUpTo(telemetry.Sensitive) {
		if a.Level == telemetry.Sensitive && strings.Contains(asString(a.Value), "Maria Silva") {
			found = true
		}
	}
	if !found {
		t.Fatal("os argumentos da ferramenta deveriam estar marcados como Sensitive")
	}
}

func asString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func TestNoTracerChangesNothing(t *testing.T) {
	h, _ := newHarness(t, nil)
	h.User("oi").ExpectMessage("ask.nome")
}

func TestTraceCrossesIngressProcessorDeliverer(t *testing.T) {
	tr := gobotlibtest.NewTracer()
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, guided.New())
	ing, _ := runtime.NewIngress(k.In, runtime.WithIngressTracer(tr))
	proc, err := runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithClock(k.Clock), runtime.WithTracer(tr))
	if err != nil {
		t.Fatal(err)
	}
	sender := gobotlibtest.NewSender(gobotlib.Capabilities{Buttons: true})
	del, err := runtime.NewDeliverer(k.Out, map[gobotlib.ChannelID]gobotlib.Sender{"test": sender}, runtime.WithDelivererClock(k.Clock), runtime.WithDelivererTracer(tr))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	in := gobotlib.InboundMessage{ID: "m1", Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: "oi"}}
	if err := ing.Submit(ctx, in); err != nil {
		t.Fatal(err)
	}
	for _, env := range k.In.PopAll() {
		if err := proc.Ingest(ctx, env); err != nil {
			t.Fatal(err)
		}
	}
	k.Clock.Advance(10 * time.Second)
	if n, err := proc.ProcessDue(ctx); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	for _, env := range k.Out.PopAll() {
		if err := del.Deliver(ctx, env); err != nil {
			t.Fatal(err)
		}
	}
	ingress, batch, deliver := tr.Named("runtime.ingress"), tr.Named("runtime.process_batch"), tr.Named("runtime.deliver")
	if len(ingress) != 1 || len(batch) != 1 || len(deliver) == 0 {
		t.Fatalf("spans: ingress=%d batch=%d deliver=%d", len(ingress), len(batch), len(deliver))
	}
	if batch[0].TraceID != ingress[0].TraceID || deliver[0].TraceID != ingress[0].TraceID {
		t.Fatalf("o mesmo trace deve atravessar as filas: %s %s %s", ingress[0].TraceID, batch[0].TraceID, deliver[0].TraceID)
	}
	if batch[0].ParentID != ingress[0].ID || deliver[0].ParentID != batch[0].ID {
		t.Fatalf("pais: batch<-%s deliver<-%s", batch[0].ParentID, deliver[0].ParentID)
	}
	// O turno do Bot é filho do lote.
	if turn := tr.Named("gobotlib.handle"); len(turn) != 1 || turn[0].TraceID != ingress[0].TraceID {
		t.Fatal("o turno do Bot pertence ao mesmo trace")
	}
}

func TestBatchWithMessagesFromDifferentTracesKeepsEveryFamily(t *testing.T) {
	tr := gobotlibtest.NewTracer()
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	ing, _ := runtime.NewIngress(k.In, runtime.WithIngressTracer(tr))
	proc, _ := runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithClock(k.Clock), runtime.WithTracer(tr))
	ctx := context.Background()
	for _, id := range []string{"m1", "m2", "m3"} { // cada Submit é uma requisição de webhook com trace próprio
		in := gobotlib.InboundMessage{ID: id, Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: id}}
		if err := ing.Submit(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, env := range k.In.PopAll() {
		if err := proc.Ingest(ctx, env); err != nil {
			t.Fatal(err)
		}
	}
	k.Clock.Advance(10 * time.Second)
	if n, err := proc.ProcessDue(ctx); err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	ingress := tr.Named("runtime.ingress")
	batch := tr.Named("runtime.process_batch")
	if len(ingress) != 3 || len(batch) != 1 {
		t.Fatalf("ingress=%d batch=%d", len(ingress), len(batch))
	}
	if batch[0].TraceID != ingress[0].TraceID || batch[0].ParentID != ingress[0].ID {
		t.Fatal("o lote continua o trace da primeira mensagem")
	}
	if len(batch[0].Links) != 2 || batch[0].Links[0] != ingress[1].TraceID || batch[0].Links[1] != ingress[2].TraceID {
		t.Fatalf("o lote deve ligar os traces das demais mensagens: %v (esperava %s, %s)", batch[0].Links, ingress[1].TraceID, ingress[2].TraceID)
	}
}

func TestEverySpanOfATurnBelongsToTheSameTrace(t *testing.T) {
	for name, eng := range map[string]gobotlib.Option{"programado": nil, "agente": gobotlib.WithEngine(agent.New()), "guiado": gobotlib.WithEngine(guided.New())} {
		t.Run(name, func(t *testing.T) {
			h, k, tr := tracedHarness(t, eng)
			for _, f := range []string{"nome", "email", "cidade"} {
				k.Decisions.On("confirma_" + f).Yes(0.97)
				k.Decisions.On("extrai_"+f).Extract("Maria", 0.97)
			}
			k.Decisions.On("rota").Choose("responder_campo", 0.97)
			k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria"}}`).ThenText("ok")
			h.User("oi")
			h.User("Maria")
			roots := tr.Named("gobotlib.handle")
			for _, s := range tr.Spans() {
				if s.ParentID == "" && s.Name != "gobotlib.handle" {
					t.Fatalf("span órfão %q: sem pai", s.Name)
				}
			}
			byID := map[string]*gobotlibtest.RecordedSpan{}
			for _, s := range tr.Spans() {
				byID[s.ID] = s
			}
			for _, s := range tr.Spans() {
				root := s
				for root.ParentID != "" {
					root = byID[root.ParentID]
				}
				if root.Name != "gobotlib.handle" || root.TraceID != s.TraceID {
					t.Fatalf("o span %q saiu da família do turno", s.Name)
				}
			}
			if len(roots) != 2 {
				t.Fatalf("turnos = %d", len(roots))
			}
		})
	}
}
