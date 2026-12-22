package telemetry_test

import (
	"context"
	"errors"
	"testing"

	"github.com/np-d/gobotlib/telemetry"
)

type recTracer struct{ names []string }

func (r *recTracer) Start(ctx context.Context, name string, _ ...telemetry.Attr) (context.Context, telemetry.Span) {
	r.names = append(r.names, name)
	_, sp := telemetry.Noop{}.Start(ctx, name)
	return ctx, sp
}

func TestNoopIsDefaultAndSafe(t *testing.T) {
	ctx, span := telemetry.Start(context.Background(), "x", telemetry.String("a", "b"))
	span.SetAttributes(telemetry.Int("n", 1), telemetry.Bool("b", true), telemetry.Float("f", 1.5))
	span.AddEvent("e")
	span.RecordError(errors.New("boom"))
	span.End()
	span.End()
	if ctx == nil {
		t.Fatal("ctx nulo")
	}
	if _, ok := telemetry.From(context.Background()).(telemetry.Noop); !ok {
		t.Fatal("o padrão é Noop")
	}
	if _, ok := telemetry.From(telemetry.WithTracer(context.Background(), nil)).(telemetry.Noop); !ok {
		t.Fatal("tracer nulo vira Noop")
	}
}

func TestLevels(t *testing.T) {
	if telemetry.String("k", "v").Level != telemetry.Always {
		t.Fatal("padrão é Always")
	}
	a := telemetry.Debug(telemetry.Int("k", 1))
	if a.Level != telemetry.DebugOnly || a.Value != 1 {
		t.Fatalf("%+v", a)
	}
	if telemetry.Redacted(telemetry.String("k", "v")).Level != telemetry.Sensitive {
		t.Fatal("Redacted")
	}
}

func TestStartUsesContextTracer(t *testing.T) {
	r := &recTracer{}
	ctx := telemetry.WithTracer(context.Background(), r)
	telemetry.Start(ctx, "a")
	telemetry.Start(ctx, "b")
	if len(r.names) != 2 || r.names[1] != "b" {
		t.Fatalf("names = %v", r.names)
	}
}

func TestPropagationIsOptional(t *testing.T) {
	meta := map[string]string{}
	telemetry.Inject(context.Background(), meta) // Noop não propaga
	if len(meta) != 0 {
		t.Fatal("Noop não grava meta")
	}
	telemetry.Inject(context.Background(), nil)
	ctx := context.Background()
	if telemetry.Extract(ctx, map[string]string{"a": "b"}) != ctx {
		t.Fatal("sem propagador, o contexto não muda")
	}
}

func TestStartLinkedFallsBackToStart(t *testing.T) {
	r := &recTracer{}
	ctx := telemetry.WithTracer(context.Background(), r)
	telemetry.StartLinked(ctx, "lote", []context.Context{context.Background()})
	telemetry.StartLinked(ctx, "sem-links", nil)
	if len(r.names) != 2 {
		t.Fatalf("sem suporte a links vale Start: %v", r.names)
	}
}
