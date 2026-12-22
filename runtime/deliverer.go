package runtime

import (
	"context"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/np-d/gobotlib"
)

// Deliverer consome a fila de saída e envia pelo Sender do canal.
//
//   - Retry com backoff exponencial somente para erros Retryable() (rate limit,
//     5xx). Erros de rede sem resposta não são repetidos automaticamente: há
//     risco de mensagem duplicada ao usuário.
//   - Após N falhas, ou num erro não transitório, a mensagem vai para a dead
//     letter (se configurada); sem dead letter, é descartada com log de erro.
//   - Deduplica por id_msg + índice (OutboundMessage.ID): uma resposta já
//     enviada por esta instância não é enviada de novo numa reentrega. A
//     deduplicação durável entre instâncias é do adaptador do Sender/fila.
//   - A fila não garante ordem; para que as respostas de um turno cheguem na
//     ordem, a fila ou o Sender do adaptador deve preservá-la.
type Deliverer struct {
	q        Queue
	senders  map[gobotlib.ChannelID]gobotlib.Sender
	clock    Clock
	logger   *slog.Logger
	attempts int
	base     time.Duration
	maxWait  time.Duration
	dlq      Queue
	dedupCap int
	tracer   telemetry.Tracer

	mu    sync.Mutex
	sent  map[string]struct{}
	order []string
}

// DelivererOption configura o Deliverer.
type DelivererOption func(*Deliverer)

// WithMaxAttempts define o total de tentativas de envio por mensagem (padrão 3).
func WithMaxAttempts(n int) DelivererOption { return func(d *Deliverer) { d.attempts = n } }

// WithBackoff define o backoff exponencial: base, 2*base, 4*base... limitado a
// max (padrão 500ms e 30s).
func WithBackoff(base, max time.Duration) DelivererOption {
	return func(d *Deliverer) { d.base, d.maxWait = base, max }
}

// WithDeadLetter define a fila das mensagens que falharam definitivamente.
func WithDeadLetter(q Queue) DelivererOption { return func(d *Deliverer) { d.dlq = q } }

// WithDelivererClock injeta o relógio do Deliverer.
func WithDelivererClock(c Clock) DelivererOption { return func(d *Deliverer) { d.clock = c } }

// WithDelivererLogger injeta o logger do Deliverer.
func WithDelivererLogger(l *slog.Logger) DelivererOption {
	return func(d *Deliverer) {
		if l != nil {
			d.logger = l
		}
	}
}

// WithDelivererTracer liga os traces do Deliverer, continuando o trace de Envelope.Meta.
func WithDelivererTracer(t telemetry.Tracer) DelivererOption {
	return func(d *Deliverer) { d.tracer = t }
}

// WithDedupSize define quantos IDs enviados são lembrados para deduplicar (padrão 10000).
func WithDedupSize(n int) DelivererOption { return func(d *Deliverer) { d.dedupCap = n } }

// NewDeliverer cria o Deliverer com um Sender por canal.
func NewDeliverer(q Queue, senders map[gobotlib.ChannelID]gobotlib.Sender, opts ...DelivererOption) (*Deliverer, error) {
	d := &Deliverer{q: q, senders: senders, clock: SystemClock{}, logger: slog.New(slog.DiscardHandler),
		attempts: 3, base: 500 * time.Millisecond, maxWait: 30 * time.Second, dedupCap: 10000, sent: map[string]struct{}{}}
	for _, o := range opts {
		o(d)
	}
	if q == nil || len(senders) == 0 {
		return nil, fmt.Errorf("%w: Deliverer exige fila e ao menos um Sender", gobotlib.ErrInvalidConfig)
	}
	for ch, s := range senders {
		if s == nil {
			return nil, fmt.Errorf("%w: Sender nulo para o canal %q", gobotlib.ErrInvalidConfig, ch)
		}
	}
	if d.attempts < 1 || d.base <= 0 || d.maxWait < d.base || d.dedupCap < 1 {
		return nil, fmt.Errorf("%w: parâmetros do Deliverer inválidos", gobotlib.ErrInvalidConfig)
	}
	return d, nil
}

// Run consome a fila de saída até o contexto ser cancelado.
func (d *Deliverer) Run(ctx context.Context) error {
	err := d.q.Consume(ctx, d.Deliver)
	if err != nil && ctx.Err() != nil {
		return nil
	}
	return err
}

// Deliver é o handler do Consume: envia uma resposta. Devolver nil é o ack.
// Só devolve erro se o contexto for cancelado no meio (a mensagem será reentregue).
func (d *Deliverer) Deliver(ctx context.Context, env Envelope) error {
	if env.Kind != KindOutbound || env.Outbound == nil {
		d.logger.Error("envelope de saída inválido descartado", "id", env.ID, "kind", env.Kind)
		return nil
	}
	if d.tracer != nil {
		ctx = telemetry.WithTracer(ctx, d.tracer)
	}
	ctx = telemetry.Extract(ctx, env.Meta)
	ctx, span := telemetry.Start(ctx, "runtime.deliver", telemetry.String("channel", string(env.Outbound.Channel)))
	defer span.End()
	out := *env.Outbound
	if d.alreadySent(out.ID) {
		span.AddEvent("deliver.duplicate")
		return nil
	}
	sender, ok := d.senders[out.Channel]
	if !ok {
		return d.deadLetter(ctx, env, fmt.Errorf("%w: sem Sender para o canal %q", gobotlib.ErrInvalidConfig, out.Channel))
	}
	out = degrade(out, sender.Capabilities())
	var lastErr error
	for attempt := 1; attempt <= d.attempts; attempt++ {
		lastErr = sender.Send(ctx, out)
		span.SetAttributes(telemetry.Int("deliver.attempts", attempt))
		if lastErr != nil {
			span.RecordError(lastErr)
		}
		if lastErr == nil {
			d.markSent(out.ID)
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err() // encerrando: reentrega depois
		}
		if !gobotlib.IsRetryable(lastErr) {
			break
		}
		if attempt < d.attempts {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-d.clock.After(d.backoff(attempt)):
			}
		}
	}
	return d.deadLetter(ctx, env, lastErr)
}

func (d *Deliverer) backoff(attempt int) time.Duration {
	w := d.base
	for i := 1; i < attempt && w < d.maxWait; i++ {
		w *= 2
	}
	return min(w, d.maxWait)
}

func (d *Deliverer) deadLetter(ctx context.Context, env Envelope, cause error) error {
	d.logger.Error("envio falhou definitivamente", "message", env.Outbound.ID, "error", cause)
	if d.dlq == nil {
		return nil
	}
	env.Error = cause.Error()
	payload, err := env.Encode()
	if err != nil {
		return nil
	}
	if err := d.dlq.Publish(ctx, env.Outbound.To, payload); err != nil {
		return fmt.Errorf("runtime: publicar na dead letter: %w", err) // sem ack: reentrega
	}
	return nil
}

func (d *Deliverer) alreadySent(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.sent[id]
	return ok
}

func (d *Deliverer) markSent(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, ok := d.sent[id]; ok {
		return
	}
	d.sent[id] = struct{}{}
	d.order = append(d.order, id)
	if len(d.order) > d.dedupCap {
		delete(d.sent, d.order[0])
		d.order = d.order[1:]
	}
}

// degrade converte mensagens com botões em texto quando o canal não os suporta,
// e corta textos acima do limite do canal.
func degrade(m gobotlib.OutboundMessage, c gobotlib.Capabilities) gobotlib.OutboundMessage {
	if b, ok := m.Body.(gobotlib.OutboundButtons); ok && !c.Buttons {
		var sb strings.Builder
		sb.WriteString(b.Body)
		for i, btn := range b.Buttons {
			sb.WriteString(fmt.Sprintf("\n%d. %s", i+1, btn.Title))
		}
		m.Body = gobotlib.OutboundText{Body: sb.String()}
	}
	if t, ok := m.Body.(gobotlib.OutboundText); ok && c.MaxTextLen > 0 {
		if r := []rune(t.Body); len(r) > c.MaxTextLen {
			m.Body = gobotlib.OutboundText{Body: string(r[:c.MaxTextLen])}
		}
	}
	return m
}
