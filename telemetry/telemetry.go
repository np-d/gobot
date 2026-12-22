// Package telemetry define a porta mínima de traces da lib. Não depende de
// nenhum SDK: o adaptador pronto para OpenTelemetry vive em adapters/otel, em
// módulo separado, e a aplicação o liga com gobotlib.WithTracer.
//
// O tracer viaja no context.Context. O Bot o coloca no contexto no início de
// cada turno, e toda camada (motores, decisão, ferramentas, runtime) abre spans
// com Start sem receber nada por parâmetro. Sem tracer, vale o no-op: custo
// mínimo e nenhuma mudança de comportamento.
//
// Privacidade: cada atributo declara o nível de sensibilidade. O adaptador
// descarta o que não deve sair no modo atual (produção, debug ou debug com
// valores); o código instrumentado nunca decide isso sozinho.
package telemetry

import "context"

// Level é a sensibilidade de um atributo.
type Level int

const (
	// Always: metadado seguro, sai em produção (fluxo, motor, papel, contagens, ids).
	Always Level = iota
	// DebugOnly: detalhe técnico que só sai no modo debug (faixas, probabilidades, nomes de campo).
	DebugOnly
	// Sensitive: dado do usuário (texto, valores de campos, argumentos). Só sai no
	// modo debug com valores explicitamente habilitados.
	Sensitive
)

// Attr é um atributo de span.
type Attr struct {
	Key   string
	Value any
	Level Level
}

// String cria um atributo seguro com valor texto.
func String(key, v string) Attr { return Attr{Key: key, Value: v} }

// Int cria um atributo seguro inteiro.
func Int(key string, v int) Attr { return Attr{Key: key, Value: v} }

// Bool cria um atributo seguro booleano.
func Bool(key string, v bool) Attr { return Attr{Key: key, Value: v} }

// Float cria um atributo seguro decimal.
func Float(key string, v float64) Attr { return Attr{Key: key, Value: v} }

// Debug rebaixa o atributo para DebugOnly.
func Debug(a Attr) Attr { a.Level = DebugOnly; return a }

// Redacted marca o atributo como Sensitive (dado do usuário).
func Redacted(a Attr) Attr { a.Level = Sensitive; return a }

// Span é um trecho medido do trabalho.
type Span interface {
	// SetAttributes acrescenta atributos ao span.
	SetAttributes(attrs ...Attr)
	// AddEvent registra um evento pontual no span.
	AddEvent(name string, attrs ...Attr)
	// RecordError registra o erro e marca o span como falho. Nunca altera o erro.
	RecordError(err error)
	// End encerra o span. Chamar duas vezes é inofensivo.
	End()
}

// Tracer cria spans.
type Tracer interface {
	// Start abre um span filho do span do contexto e devolve o novo contexto.
	Start(ctx context.Context, name string, attrs ...Attr) (context.Context, Span)
}

// Propagator é opcional: um Tracer que o implementa propaga o contexto de trace
// pelas filas (Envelope.Meta), por exemplo no formato W3C traceparent.
type Propagator interface {
	// Inject grava o contexto de trace do ctx em meta.
	Inject(ctx context.Context, meta map[string]string)
	// Extract devolve um contexto com o trace guardado em meta.
	Extract(ctx context.Context, meta map[string]string) context.Context
}

// Linker é opcional: um Tracer que o implementa sabe ligar o span a outros
// traces (links). O Processor usa isso quando um lote reúne mensagens que
// vieram de traces diferentes, para nenhuma delas perder a família.
type Linker interface {
	// StartLinked é como Start, mas liga o novo span aos spans dos contextos em links.
	StartLinked(ctx context.Context, name string, links []context.Context, attrs ...Attr) (context.Context, Span)
}

// StartLinked abre um span ligado aos traces de links. Se o tracer não suporta
// links, abre um span comum.
func StartLinked(ctx context.Context, name string, links []context.Context, attrs ...Attr) (context.Context, Span) {
	if l, ok := From(ctx).(Linker); ok && len(links) > 0 {
		return l.StartLinked(ctx, name, links, attrs...)
	}
	return Start(ctx, name, attrs...)
}

type noopSpan struct{}

func (noopSpan) SetAttributes(...Attr)    {}
func (noopSpan) AddEvent(string, ...Attr) {}
func (noopSpan) RecordError(error)        {}
func (noopSpan) End()                     {}

// Noop é o tracer que não faz nada. É o padrão.
type Noop struct{}

// Start implementa Tracer.
func (Noop) Start(ctx context.Context, _ string, _ ...Attr) (context.Context, Span) {
	return ctx, noopSpan{}
}

type ctxKey struct{}

// WithTracer devolve um contexto que carrega o tracer. Um tracer nulo vira Noop.
func WithTracer(ctx context.Context, t Tracer) context.Context {
	if t == nil {
		t = Noop{}
	}
	return context.WithValue(ctx, ctxKey{}, t)
}

// From devolve o tracer do contexto, ou Noop.
func From(ctx context.Context) Tracer {
	if t, ok := ctx.Value(ctxKey{}).(Tracer); ok {
		return t
	}
	return Noop{}
}

// Start abre um span com o tracer do contexto.
func Start(ctx context.Context, name string, attrs ...Attr) (context.Context, Span) {
	return From(ctx).Start(ctx, name, attrs...)
}

// Inject grava o contexto de trace em meta, se o tracer propaga (senão, não faz nada).
func Inject(ctx context.Context, meta map[string]string) {
	if p, ok := From(ctx).(Propagator); ok && meta != nil {
		p.Inject(ctx, meta)
	}
}

// Extract devolve o contexto com o trace de meta, se o tracer propaga.
func Extract(ctx context.Context, meta map[string]string) context.Context {
	if p, ok := From(ctx).(Propagator); ok && len(meta) > 0 {
		return p.Extract(ctx, meta)
	}
	return ctx
}
