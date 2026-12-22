// Package otel é o adaptador pronto de traces da gobotlib para OpenTelemetry.
// Vive em módulo próprio para que a raiz da lib continue sem dependências.
//
// Uso:
//
//	tr, err := otel.New(otel.WithTracerProvider(tp))          // produção
//	tr, err := otel.New(otel.WithTracerProvider(tp), otel.WithDebug()) // debug
//	bot, err := gobotlib.New(store, gobotlib.WithTracer(tr), ...)
//
// Privacidade: em produção só saem atributos de nível telemetry.Always (fluxo,
// motor, papel, contagens). Texto do usuário, valores de campos e argumentos
// de ferramentas só saem com WithDebug e WithDebugValues juntos. Mensagens de
// erro também só vão ao span no modo debug; em produção vai só o tipo do erro.
//
// O adaptador nunca usa o TracerProvider nem o propagador globais do OpenTelemetry.
package otel

import (
	"context"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/telemetry"
)

// ScopeName é o nome do escopo de instrumentação dos spans da lib.
const ScopeName = "github.com/np-d/gobotlib"

// Tracer implementa telemetry.Tracer e telemetry.Propagator sobre o OpenTelemetry.
type Tracer struct {
	tracer      trace.Tracer
	propagator  propagation.TextMapPropagator
	service     string
	extra       []attribute.KeyValue
	debug       bool
	debugValues bool
}

// Option configura o Tracer.
type Option func(*Tracer)

// WithTracerProvider define o TracerProvider (obrigatório; nunca se usa o global).
func WithTracerProvider(p trace.TracerProvider) Option {
	return func(t *Tracer) { t.setProvider(p) }
}

// WithPropagator define o propagador das filas (padrão W3C Trace Context).
func WithPropagator(p propagation.TextMapPropagator) Option {
	return func(t *Tracer) { t.propagator = p }
}

// WithServiceName acrescenta o atributo gobotlib.service a todos os spans, útil
// quando vários bots compartilham o mesmo processo.
func WithServiceName(name string) Option { return func(t *Tracer) { t.service = name } }

// WithDebug liga os atributos de nível DebugOnly (faixas, nomes de campos,
// modelos) e as mensagens de erro nos spans.
func WithDebug() Option { return func(t *Tracer) { t.debug = true } }

// WithDebugValues libera também os atributos Sensitive (texto do usuário,
// valores de campos, argumentos de ferramentas). Só tem efeito com WithDebug.
// Use apenas em ambientes controlados.
func WithDebugValues() Option { return func(t *Tracer) { t.debugValues = true } }

// WithAttributes acrescenta atributos fixos a todos os spans.
func WithAttributes(kv ...attribute.KeyValue) Option {
	return func(t *Tracer) { t.extra = append(t.extra, kv...) }
}

// New cria o Tracer. Devolve erro se não houver TracerProvider ou se
// WithDebugValues for usado sem WithDebug.
func New(opts ...Option) (*Tracer, error) {
	t := &Tracer{propagator: propagation.TraceContext{}}
	for _, o := range opts {
		o(t)
	}
	if t.tracer == nil {
		return nil, fmt.Errorf("%w: o adaptador OpenTelemetry exige WithTracerProvider (o provider global não é usado)", gobotlib.ErrInvalidConfig)
	}
	if t.propagator == nil {
		return nil, fmt.Errorf("%w: propagador nulo", gobotlib.ErrInvalidConfig)
	}
	if t.debugValues && !t.debug {
		return nil, errors.Join(gobotlib.ErrInvalidConfig, errors.New("WithDebugValues exige WithDebug"))
	}
	return t, nil
}

func (t *Tracer) setProvider(p trace.TracerProvider) {
	if p != nil {
		t.tracer = p.Tracer(ScopeName)
	}
}

func (t *Tracer) allowed(l telemetry.Level) bool {
	switch l {
	case telemetry.Always:
		return true
	case telemetry.DebugOnly:
		return t.debug
	default:
		return t.debug && t.debugValues
	}
}

func (t *Tracer) convert(attrs []telemetry.Attr) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(attrs))
	for _, a := range attrs {
		if !t.allowed(a.Level) {
			continue
		}
		switch v := a.Value.(type) {
		case string:
			out = append(out, attribute.String(a.Key, v))
		case int:
			out = append(out, attribute.Int(a.Key, v))
		case bool:
			out = append(out, attribute.Bool(a.Key, v))
		case float64:
			out = append(out, attribute.Float64(a.Key, v))
		default:
			out = append(out, attribute.String(a.Key, fmt.Sprint(v)))
		}
	}
	return out
}

// Start implementa telemetry.Tracer.
func (t *Tracer) Start(ctx context.Context, name string, attrs ...telemetry.Attr) (context.Context, telemetry.Span) {
	kv := t.convert(attrs)
	kv = append(kv, t.extra...)
	if t.service != "" {
		kv = append(kv, attribute.String("gobotlib.service", t.service))
	}
	ctx, sp := t.tracer.Start(ctx, name, trace.WithAttributes(kv...))
	return ctx, &span{t: t, s: sp}
}

// StartLinked implementa telemetry.Linker: liga o span aos traces de links.
func (t *Tracer) StartLinked(ctx context.Context, name string, links []context.Context, attrs ...telemetry.Attr) (context.Context, telemetry.Span) {
	kv := t.convert(attrs)
	kv = append(kv, t.extra...)
	if t.service != "" {
		kv = append(kv, attribute.String("gobotlib.service", t.service))
	}
	var ls []trace.Link
	for _, c := range links {
		if l := trace.LinkFromContext(c); l.SpanContext.IsValid() {
			ls = append(ls, l)
		}
	}
	ctx, sp := t.tracer.Start(ctx, name, trace.WithAttributes(kv...), trace.WithLinks(ls...))
	return ctx, &span{t: t, s: sp}
}

// Inject implementa telemetry.Propagator.
func (t *Tracer) Inject(ctx context.Context, meta map[string]string) {
	t.propagator.Inject(ctx, propagation.MapCarrier(meta))
}

// Extract implementa telemetry.Propagator.
func (t *Tracer) Extract(ctx context.Context, meta map[string]string) context.Context {
	return t.propagator.Extract(ctx, propagation.MapCarrier(meta))
}

type span struct {
	t *Tracer
	s trace.Span
}

func (s *span) SetAttributes(attrs ...telemetry.Attr) { s.s.SetAttributes(s.t.convert(attrs)...) }

func (s *span) AddEvent(name string, attrs ...telemetry.Attr) {
	s.s.AddEvent(name, trace.WithAttributes(s.t.convert(attrs)...))
}

// RecordError marca o span como falho. Em produção registra só o tipo do erro:
// a mensagem pode conter dados do usuário.
func (s *span) RecordError(err error) {
	if err == nil {
		return
	}
	s.s.SetStatus(codes.Error, "")
	if s.t.debug {
		s.s.RecordError(err)
		return
	}
	s.s.AddEvent("exception", trace.WithAttributes(attribute.String("exception.type", fmt.Sprintf("%T", err))))
}

func (s *span) End() { s.s.End() }

var (
	_ telemetry.Tracer     = (*Tracer)(nil)
	_ telemetry.Propagator = (*Tracer)(nil)
	_ telemetry.Linker     = (*Tracer)(nil)
)
