package runtime

import (
	"context"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"

	"github.com/np-d/gobotlib"
)

// Ingress implementa gobotlib.Inbox: serializa a mensagem e a publica na fila
// de entrada com deduplicação. Só retorna sucesso depois da gravação durável
// (garantida pelo adaptador da fila).
type Ingress struct {
	q      Queue
	tracer telemetry.Tracer
}

// IngressOption configura o Ingress.
type IngressOption func(*Ingress)

// WithIngressTracer liga os traces do Ingress: o contexto de trace do webhook
// é gravado em Envelope.Meta e segue pela fila até o Deliverer.
func WithIngressTracer(t telemetry.Tracer) IngressOption { return func(i *Ingress) { i.tracer = t } }

// NewIngress cria o Ingress sobre a fila de entrada.
func NewIngress(q Queue, opts ...IngressOption) (*Ingress, error) {
	if q == nil {
		return nil, fmt.Errorf("%w: Ingress sem Queue", gobotlib.ErrInvalidConfig)
	}
	i := &Ingress{q: q}
	for _, o := range opts {
		o(i)
	}
	return i, nil
}

// Submit publica a mensagem com dedupKey = canal:id_msg. Uma mensagem repetida
// (reentrega do provedor) é ignorada sem erro.
func (i *Ingress) Submit(ctx context.Context, in gobotlib.InboundMessage) error {
	if in.ID == "" {
		return fmt.Errorf("%w: mensagem sem ID", gobotlib.ErrInvalidMessage)
	}
	if i.tracer != nil {
		ctx = telemetry.WithTracer(ctx, i.tracer)
	}
	ctx, span := telemetry.Start(ctx, "runtime.ingress", telemetry.String("channel", string(in.Channel)))
	defer span.End()
	meta := map[string]string{}
	for k, v := range MetaFrom(ctx) {
		meta[k] = v
	}
	telemetry.Inject(ctx, meta)
	payload, err := Envelope{Kind: KindInbound, Meta: meta, Inbound: &in}.Encode()
	if err != nil {
		return fmt.Errorf("runtime: serializar mensagem: %w", err)
	}
	if _, err := i.q.PublishUnique(ctx, string(in.Channel)+":"+in.ID, in.ConversationKey(), payload); err != nil {
		span.RecordError(err)
		return fmt.Errorf("runtime: publicar na fila de entrada: %w", err)
	}
	return nil
}

var _ gobotlib.Inbox = (*Ingress)(nil)
