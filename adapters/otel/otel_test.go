package otel_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine/agent"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/runtime"
	"github.com/np-d/gobotlib/telemetry"

	gotel "github.com/np-d/gobotlib/adapters/otel"
)

func provider() (*sdktrace.TracerProvider, *tracetest.InMemoryExporter) {
	exp := tracetest.NewInMemoryExporter()
	return sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)), exp
}

func mustNew(t *testing.T, opts ...gotel.Option) *gotel.Tracer {
	t.Helper()
	tr, err := gotel.New(opts...)
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestNewValidation(t *testing.T) {
	tp, _ := provider()
	for name, opts := range map[string][]gotel.Option{
		"sem provider":      nil,
		"provider nulo":     {gotel.WithTracerProvider(nil)},
		"propagador nulo":   {gotel.WithTracerProvider(tp), gotel.WithPropagator(nil)},
		"valores sem debug": {gotel.WithTracerProvider(tp), gotel.WithDebugValues()},
	} {
		if _, err := gotel.New(opts...); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := gotel.New(gotel.WithTracerProvider(tp), gotel.WithDebug(), gotel.WithDebugValues(), gotel.WithServiceName("x"), gotel.WithAttributes(attribute.String("k", "v")), gotel.WithPropagator(propagation.TraceContext{})); err != nil {
		t.Fatal(err)
	}
}

func attrs(kv []attribute.KeyValue) map[string]string {
	m := map[string]string{}
	for _, a := range kv {
		m[string(a.Key)] = a.Value.Emit()
	}
	return m
}

func TestLevelFiltering(t *testing.T) {
	cases := []struct {
		name string
		opts []gotel.Option
		want map[string]bool // chave → deve existir
	}{
		{"produção", nil, map[string]bool{"safe": true, "dbg": false, "secret": false}},
		{"debug", []gotel.Option{gotel.WithDebug()}, map[string]bool{"safe": true, "dbg": true, "secret": false}},
		{"debug com valores", []gotel.Option{gotel.WithDebug(), gotel.WithDebugValues()}, map[string]bool{"safe": true, "dbg": true, "secret": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tp, exp := provider()
			tr := mustNew(t, append([]gotel.Option{gotel.WithTracerProvider(tp), gotel.WithServiceName("bot-a"), gotel.WithAttributes(attribute.String("env", "test"))}, tc.opts...)...)
			_, sp := tr.Start(context.Background(), "x",
				telemetry.String("safe", "1"), telemetry.Debug(telemetry.String("dbg", "2")), telemetry.Redacted(telemetry.String("secret", "3")),
				telemetry.Int("n", 1), telemetry.Bool("b", true), telemetry.Float("f", 1.5), telemetry.Attr{Key: "o", Value: struct{}{}})
			sp.SetAttributes(telemetry.Int("later", 2))
			sp.AddEvent("ev", telemetry.String("safe", "1"), telemetry.Redacted(telemetry.String("secret", "3")))
			sp.End()
			span := exp.GetSpans()[0]
			got := attrs(span.Attributes)
			for k, want := range tc.want {
				if _, ok := got[k]; ok != want {
					t.Errorf("atributo %q presente=%v, esperava %v", k, ok, want)
				}
			}
			if got["gobotlib.service"] != "bot-a" || got["env"] != "test" || got["later"] != "2" || got["n"] != "1" {
				t.Errorf("atributos = %v", got)
			}
			if _, leaked := attrs(span.Events[0].Attributes)["secret"]; leaked != tc.want["secret"] {
				t.Errorf("evento: secret presente=%v", leaked)
			}
		})
	}
}

func TestRecordErrorHidesMessageInProduction(t *testing.T) {
	for _, debug := range []bool{false, true} {
		tp, exp := provider()
		opts := []gotel.Option{gotel.WithTracerProvider(tp)}
		if debug {
			opts = append(opts, gotel.WithDebug())
		}
		tr := mustNew(t, opts...)
		_, sp := tr.Start(context.Background(), "x")
		sp.RecordError(errors.New("e-mail inválido: maria@secreto.com"))
		sp.RecordError(nil)
		sp.End()
		span := exp.GetSpans()[0]
		if span.Status.Code != codes.Error {
			t.Fatal("o span deve ficar com status de erro")
		}
		var all strings.Builder
		for _, e := range span.Events {
			all.WriteString(e.Name)
			for _, a := range e.Attributes {
				all.WriteString(a.Value.Emit())
			}
		}
		if leaked := strings.Contains(all.String(), "maria@secreto.com"); leaked != debug {
			t.Fatalf("debug=%v: mensagem do erro presente=%v (%s)", debug, leaked, all.String())
		}
		if !strings.Contains(all.String(), "errors.errorString") && !debug {
			t.Fatalf("produção registra o tipo do erro: %s", all.String())
		}
	}
}

func TestPropagationUsesMetaCarrier(t *testing.T) {
	tp, exp := provider()
	tr := mustNew(t, gotel.WithTracerProvider(tp))
	ctx, parent := tr.Start(context.Background(), "parent")
	meta := map[string]string{}
	tr.Inject(ctx, meta)
	if meta["traceparent"] == "" {
		t.Fatalf("meta = %v", meta)
	}
	parent.End()
	_, child := tr.Start(tr.Extract(context.Background(), meta), "child")
	child.End()
	spans := exp.GetSpans()
	if spans[0].SpanContext.TraceID() != spans[1].SpanContext.TraceID() || spans[1].Parent.SpanID() != spans[0].SpanContext.SpanID() {
		t.Fatal("o filho deve continuar o trace do pai")
	}
}

func TestBotEndToEndProductionHasNoUserData(t *testing.T) {
	tp, exp := provider()
	tr := mustNew(t, gotel.WithTracerProvider(tp))
	k := gobotlibtest.NewKit()
	k.UseCadastroCatalog()
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(gobotlibtest.CadastroFlow(t)), gobotlib.WithEngine(agent.New()), gobotlib.WithTracer(tr))...)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"nome", "email", "cidade"} {
		k.Decisions.On("confirma_" + f).Yes(0.97)
	}
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria Silva"}}`).ThenText("anotei")
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k))
	h.User("sou a Maria Silva")
	spans := exp.GetSpans()
	if len(spans) < 5 {
		t.Fatalf("spans = %d", len(spans))
	}
	for _, s := range spans {
		for _, a := range s.Attributes {
			if strings.Contains(strings.ToLower(a.Value.Emit()), "maria") {
				t.Fatalf("span %q vazou dado do usuário no atributo %s", s.Name, a.Key)
			}
		}
		for _, e := range s.Events {
			for _, a := range e.Attributes {
				if strings.Contains(strings.ToLower(a.Value.Emit()), "maria") {
					t.Fatalf("evento %q vazou dado do usuário", e.Name)
				}
			}
		}
	}
}

func TestTraceAcrossRuntime(t *testing.T) {
	tp, exp := provider()
	tr := mustNew(t, gotel.WithTracerProvider(tp))
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	ing, _ := runtime.NewIngress(k.In, runtime.WithIngressTracer(tr))
	proc, _ := runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithClock(k.Clock), runtime.WithTracer(tr))
	sender := gobotlibtest.NewSender(gobotlib.Capabilities{Buttons: true})
	del, _ := runtime.NewDeliverer(k.Out, map[gobotlib.ChannelID]gobotlib.Sender{"test": sender}, runtime.WithDelivererTracer(tr))
	ctx := context.Background()
	in := gobotlib.InboundMessage{ID: "m1", Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: "oi"}}
	if err := ing.Submit(ctx, in); err != nil {
		t.Fatal(err)
	}
	for _, env := range k.In.PopAll() {
		_ = proc.Ingest(ctx, env)
	}
	k.Clock.Advance(10_000_000_000)
	if _, err := proc.ProcessDue(ctx); err != nil {
		t.Fatal(err)
	}
	for _, env := range k.Out.PopAll() {
		_ = del.Deliver(ctx, env)
	}
	traces := map[string]bool{}
	names := map[string]bool{}
	for _, s := range exp.GetSpans() {
		traces[s.SpanContext.TraceID().String()] = true
		names[s.Name] = true
	}
	if len(traces) != 1 {
		t.Fatalf("um único trace do Ingress ao Deliverer: %d traces", len(traces))
	}
	for _, n := range []string{"runtime.ingress", "runtime.process_batch", "gobotlib.handle", "runtime.deliver"} {
		if !names[n] {
			t.Errorf("faltou o span %q", n)
		}
	}
}

func TestBatchLinksKeepEveryTrace(t *testing.T) {
	tp, exp := provider()
	tr := mustNew(t, gotel.WithTracerProvider(tp))
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, nil)
	ing, _ := runtime.NewIngress(k.In, runtime.WithIngressTracer(tr))
	proc, _ := runtime.NewProcessor(bot, k.In, k.Out, k.Locker, k.Buffer, runtime.WithClock(k.Clock), runtime.WithTracer(tr))
	ctx := context.Background()
	for _, id := range []string{"m1", "m2"} {
		in := gobotlib.InboundMessage{ID: id, Channel: "test", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: id}}
		if err := ing.Submit(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	for _, env := range k.In.PopAll() {
		_ = proc.Ingest(ctx, env)
	}
	k.Clock.Advance(10_000_000_000)
	if _, err := proc.ProcessDue(ctx); err != nil {
		t.Fatal(err)
	}
	var ingress []tracetest.SpanStub
	var batch tracetest.SpanStub
	for _, s := range exp.GetSpans() {
		switch s.Name {
		case "runtime.ingress":
			ingress = append(ingress, s)
		case "runtime.process_batch":
			batch = s
		}
	}
	if len(ingress) != 2 || ingress[0].SpanContext.TraceID() == ingress[1].SpanContext.TraceID() {
		t.Fatal("cada Submit tem o seu trace")
	}
	if batch.SpanContext.TraceID() != ingress[0].SpanContext.TraceID() {
		t.Fatal("o lote continua o trace da primeira mensagem")
	}
	if len(batch.Links) != 1 || batch.Links[0].SpanContext.TraceID() != ingress[1].SpanContext.TraceID() {
		t.Fatalf("links = %+v", batch.Links)
	}
}
