package gobotlibtest

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/np-d/gobotlib/telemetry"
)

// RecordedSpan é um span capturado pelo Tracer de teste.
type RecordedSpan struct {
	ID, ParentID string
	TraceID      string
	Name         string
	Attrs        []telemetry.Attr
	Events       []string
	// Links são os trace ids ligados a este span (lotes com vários traces).
	Links  []string
	Errors []error
	Ended  bool
}

// Attr devolve o valor do atributo (ou nil).
func (s *RecordedSpan) Attr(key string) any {
	for _, a := range s.Attrs {
		if a.Key == key {
			return a.Value
		}
	}
	return nil
}

// Tracer é um telemetry.Tracer em memória que registra todos os spans, e propaga
// o trace por Meta (implementa telemetry.Propagator) como o W3C faria.
type Tracer struct {
	mu    sync.Mutex
	spans []*RecordedSpan
	seq   int
	trace int
}

// NewTracer cria o tracer de teste.
func NewTracer() *Tracer { return &Tracer{} }

type spanKey struct{}

type liveSpan struct {
	t *Tracer
	r *RecordedSpan
}

// Start implementa telemetry.Tracer.
func (t *Tracer) Start(ctx context.Context, name string, attrs ...telemetry.Attr) (context.Context, telemetry.Span) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seq++
	r := &RecordedSpan{ID: fmt.Sprint("s", t.seq), Name: name, Attrs: append([]telemetry.Attr(nil), attrs...)}
	if p, ok := ctx.Value(spanKey{}).(*RecordedSpan); ok {
		r.ParentID, r.TraceID = p.ID, p.TraceID
	} else {
		t.trace++
		r.TraceID = fmt.Sprint("t", t.trace)
	}
	t.spans = append(t.spans, r)
	return context.WithValue(ctx, spanKey{}, r), &liveSpan{t: t, r: r}
}

// StartLinked implementa telemetry.Linker.
func (t *Tracer) StartLinked(ctx context.Context, name string, links []context.Context, attrs ...telemetry.Attr) (context.Context, telemetry.Span) {
	ctx, sp := t.Start(ctx, name, attrs...)
	ls := sp.(*liveSpan)
	t.mu.Lock()
	for _, lc := range links {
		if p, ok := lc.Value(spanKey{}).(*RecordedSpan); ok {
			ls.r.Links = append(ls.r.Links, p.TraceID)
		}
	}
	t.mu.Unlock()
	return ctx, sp
}

func (s *liveSpan) SetAttributes(a ...telemetry.Attr) {
	s.t.mu.Lock()
	s.r.Attrs = append(s.r.Attrs, a...)
	s.t.mu.Unlock()
}
func (s *liveSpan) AddEvent(name string, _ ...telemetry.Attr) {
	s.t.mu.Lock()
	s.r.Events = append(s.r.Events, name)
	s.t.mu.Unlock()
}
func (s *liveSpan) RecordError(err error) {
	s.t.mu.Lock()
	s.r.Errors = append(s.r.Errors, err)
	s.t.mu.Unlock()
}
func (s *liveSpan) End() {
	s.t.mu.Lock()
	s.r.Ended = true
	s.t.mu.Unlock()
}

// Inject implementa telemetry.Propagator.
func (t *Tracer) Inject(ctx context.Context, meta map[string]string) {
	if p, ok := ctx.Value(spanKey{}).(*RecordedSpan); ok {
		meta["traceparent"] = p.TraceID + "/" + p.ID
	}
}

// Extract implementa telemetry.Propagator.
func (t *Tracer) Extract(ctx context.Context, meta map[string]string) context.Context {
	tp, ok := meta["traceparent"]
	if !ok {
		return ctx
	}
	trace, id, _ := strings.Cut(tp, "/")
	return context.WithValue(ctx, spanKey{}, &RecordedSpan{ID: id, TraceID: trace})
}

// Spans devolve uma cópia da lista de spans, na ordem de abertura.
func (t *Tracer) Spans() []*RecordedSpan {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]*RecordedSpan(nil), t.spans...)
}

// Named devolve os spans com o nome.
func (t *Tracer) Named(name string) []*RecordedSpan {
	var out []*RecordedSpan
	for _, s := range t.Spans() {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

// AttrsUpTo devolve os atributos de todos os spans cujo nível é no máximo max;
// simula os modos do adaptador (produção = telemetry.Always).
func (t *Tracer) AttrsUpTo(max telemetry.Level) []telemetry.Attr {
	var out []telemetry.Attr
	for _, s := range t.Spans() {
		for _, a := range s.Attrs {
			if a.Level <= max {
				out = append(out, a)
			}
		}
	}
	return out
}

var (
	_ telemetry.Tracer     = (*Tracer)(nil)
	_ telemetry.Propagator = (*Tracer)(nil)
	_ telemetry.Linker     = (*Tracer)(nil)
)
