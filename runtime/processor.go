package runtime

import (
	"context"
	"errors"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/np-d/gobotlib"
)

// BatchHandler é o que o Processor precisa do Bot (*gobotlib.Bot a implementa).
type BatchHandler interface {
	// HandleBatch processa o lote como um único turno.
	HandleBatch(ctx context.Context, ins []gobotlib.InboundMessage) (gobotlib.Result, error)
	// HasActiveSession informa se a conversa tem sessão ativa.
	HasActiveSession(ctx context.Context, conversationKey string) (bool, error)
}

// Processor consome a fila de entrada, aplica o debounce e o lock por
// conversa, chama Bot.HandleBatch e publica as respostas na fila de saída.
//
// Fluxo (seção 5.7):
//  1. Consume → Buffer.Add (com o novo vencimento) → ack;
//  2. em paralelo, um laço faz Due → TryLock → Drain → HandleBatch →
//     publicação → Ack do lote → unlock.
//
// Duas mensagens da mesma conversa nunca são processadas ao mesmo tempo, nem
// com vários Processors em instâncias diferentes: o lock é por conversa.
type Processor struct {
	bot      BatchHandler
	in, out  Queue
	locker   Locker
	buffer   Buffer
	clock    Clock
	logger   *slog.Logger
	first    time.Duration
	next     time.Duration
	max      time.Duration
	lockTTL  time.Duration
	poll     time.Duration
	limit    int
	maxFails int
	tracer   telemetry.Tracer

	mu    sync.Mutex
	fails map[string]int
}

// ProcessorOption configura o Processor.
type ProcessorOption func(*Processor)

// WithDebounce define as janelas do debounce: first para a primeira mensagem da
// conversa (sem sessão ativa) e next para as demais. Padrão 5s e 2s. Nunca
// são somadas.
func WithDebounce(first, next time.Duration) ProcessorOption {
	return func(p *Processor) { p.first, p.next = first, next }
}

// WithDebounceMax define um teto para o adiamento do lote, contado desde a
// chegada da primeira mensagem do lote. Padrão: sem teto.
func WithDebounceMax(d time.Duration) ProcessorOption { return func(p *Processor) { p.max = d } }

// WithLockTTL define o TTL do lock por conversa (padrão 30s). O processamento
// de um lote recebe um prazo menor que o TTL.
func WithLockTTL(d time.Duration) ProcessorOption { return func(p *Processor) { p.lockTTL = d } }

// WithPollInterval define o intervalo do laço que busca conversas vencidas (padrão 250ms).
func WithPollInterval(d time.Duration) ProcessorOption { return func(p *Processor) { p.poll = d } }

// WithBatchLimit define quantas conversas vencidas são buscadas por ciclo (padrão 50).
func WithBatchLimit(n int) ProcessorOption { return func(p *Processor) { p.limit = n } }

// WithMaxBatchFailures define quantas falhas seguidas de um lote antes de
// descartá-lo, para não travar a conversa num lote que sempre falha (padrão 5).
func WithMaxBatchFailures(n int) ProcessorOption { return func(p *Processor) { p.maxFails = n } }

// WithClock injeta o relógio.
func WithClock(c Clock) ProcessorOption { return func(p *Processor) { p.clock = c } }

// WithTracer liga os traces do Processor: o span do lote continua o trace que veio
// do Ingress (Envelope.Meta) e é propagado às respostas.
func WithTracer(t telemetry.Tracer) ProcessorOption { return func(p *Processor) { p.tracer = t } }

// WithLogger injeta o logger; o padrão descarta os logs.
func WithLogger(l *slog.Logger) ProcessorOption {
	return func(p *Processor) {
		if l != nil {
			p.logger = l
		}
	}
}

// NewProcessor cria o Processor. Todas as dependências são obrigatórias.
func NewProcessor(bot BatchHandler, in, out Queue, locker Locker, buffer Buffer, opts ...ProcessorOption) (*Processor, error) {
	p := &Processor{bot: bot, in: in, out: out, locker: locker, buffer: buffer, clock: SystemClock{}, logger: slog.New(slog.DiscardHandler),
		first: 5 * time.Second, next: 2 * time.Second, lockTTL: 30 * time.Second, poll: 250 * time.Millisecond, limit: 50, maxFails: 5, fails: map[string]int{}}
	for _, o := range opts {
		o(p)
	}
	if bot == nil || in == nil || out == nil || locker == nil || buffer == nil {
		return nil, fmt.Errorf("%w: Processor exige Bot, filas, Locker e Buffer", gobotlib.ErrInvalidConfig)
	}
	if p.first <= 0 || p.next <= 0 || p.lockTTL <= 0 || p.poll <= 0 || p.limit < 1 || p.max < 0 || p.maxFails < 1 {
		return nil, fmt.Errorf("%w: parâmetros do Processor devem ser positivos", gobotlib.ErrInvalidConfig)
	}
	if p.max > 0 && p.max < max(p.first, p.next) {
		return nil, fmt.Errorf("%w: o teto do debounce (%s) é menor que a janela (%s)", gobotlib.ErrInvalidConfig, p.max, max(p.first, p.next))
	}
	return p, nil
}

// Run consome a fila e processa os lotes vencidos até o contexto ser cancelado.
// No encerramento, para de consumir, termina o lote em andamento e libera os
// locks. Devolve o erro do Consume, se houver.
func (p *Processor) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	consumeErr := make(chan error, 1)
	wg.Add(1)
	go func() {
		defer wg.Done()
		consumeErr <- p.in.Consume(ctx, p.Ingest)
	}()
	for ctx.Err() == nil {
		if _, err := p.ProcessDue(ctx); err != nil && ctx.Err() == nil {
			p.logger.Error("falha no ciclo do Processor", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-p.clock.After(p.poll):
		}
	}
	wg.Wait()
	if err := <-consumeErr; err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

// Ingest é o handler do Consume: calcula o vencimento (debounce) e grava o
// envelope no Buffer. Devolver nil é o ack da fila de entrada.
func (p *Processor) Ingest(ctx context.Context, env Envelope) error {
	if env.Kind != KindInbound || env.Inbound == nil {
		p.logger.Error("envelope de entrada inválido descartado", "id", env.ID, "kind", env.Kind)
		return nil // envenenado: não adianta reentregar
	}
	now := p.clock.Now()
	if env.ReceivedAt.IsZero() {
		env.ReceivedAt = now
	}
	key := env.Inbound.ConversationKey()
	pending, has, err := p.buffer.Pending(ctx, key)
	if err != nil {
		return fmt.Errorf("runtime: consultar o buffer: %w", err)
	}
	due := now.Add(p.next)
	if has {
		// Mensagem nova nunca antecipa o lote: só o estende, se necessário.
		if pending.DueAt.After(due) {
			due = pending.DueAt
		}
	} else {
		active, err := p.bot.HasActiveSession(ctx, key)
		switch {
		case err != nil:
			p.logger.Error("falha ao consultar a sessão; usando a janela curta", "conversation", key, "error", err)
		case !active:
			due = now.Add(p.first)
		}
	}
	if p.max > 0 {
		start := now
		if has {
			start = pending.FirstAt
		}
		if cap := start.Add(p.max); due.After(cap) {
			due = cap
		}
	}
	if err := p.buffer.Add(ctx, key, env, due); err != nil {
		return fmt.Errorf("runtime: gravar no buffer: %w", err)
	}
	return nil
}

// ProcessDue processa uma vez as conversas vencidas. Devolve quantos lotes
// foram concluídos. É o que o laço de Run chama; os testes o chamam direto
// com o relógio controlado.
func (p *Processor) ProcessDue(ctx context.Context) (int, error) {
	keys, err := p.buffer.Due(ctx, p.clock.Now(), p.limit)
	if err != nil {
		return 0, fmt.Errorf("runtime: buscar conversas vencidas: %w", err)
	}
	done := 0
	var errs []error
	for _, key := range keys {
		if ctx.Err() != nil {
			break
		}
		ok, err := p.processConversation(ctx, key)
		if err != nil {
			errs = append(errs, fmt.Errorf("conversa %s: %w", key, err))
			continue
		}
		if ok {
			done++
		}
	}
	return done, errors.Join(errs...)
}

func (p *Processor) processConversation(ctx context.Context, key string) (bool, error) {
	unlock, ok, err := p.locker.TryLock(ctx, key, p.lockTTL)
	if err != nil {
		return false, fmt.Errorf("lock: %w", err)
	}
	if !ok {
		return false, nil // outra instância cuida; a conversa continua no buffer
	}
	// Terminar o lote em andamento mesmo se o Run for cancelado: o prazo vem do
	// TTL do lock, e o unlock também não depende do contexto cancelado.
	work := context.WithoutCancel(ctx)
	defer func() {
		if uerr := unlock(work); uerr != nil {
			p.logger.Error("falha ao liberar o lock", "conversation", key, "error", uerr)
		}
	}()
	start := p.clock.Now()
	envs, err := p.buffer.Drain(work, key)
	if err != nil {
		return false, fmt.Errorf("drain: %w", err)
	}
	if len(envs) == 0 {
		return false, nil
	}
	ins := make([]gobotlib.InboundMessage, 0, len(envs))
	for _, e := range envs {
		if e.Inbound != nil {
			ins = append(ins, *e.Inbound)
		}
	}
	hctx, cancel := context.WithTimeout(work, p.lockTTL-p.lockTTL/5)
	defer cancel()
	if p.tracer != nil {
		hctx = telemetry.WithTracer(hctx, p.tracer)
	}
	if len(envs[0].Meta) > 0 {
		hctx = WithMeta(hctx, envs[0].Meta)
		hctx = telemetry.Extract(hctx, envs[0].Meta)
	}
	// Um lote pode reunir mensagens de traces diferentes: o span do lote continua
	// o trace da primeira e liga as demais por links, para nenhuma perder a família.
	var links []context.Context
	for _, e := range envs[1:] {
		if len(e.Meta) > 0 && !maps.Equal(e.Meta, envs[0].Meta) {
			links = append(links, telemetry.Extract(telemetry.WithTracer(context.Background(), telemetry.From(hctx)), e.Meta))
		}
	}
	hctx, span := telemetry.StartLinked(hctx, "runtime.process_batch", links, telemetry.Int("batch.size", len(envs)))
	err = p.handle(hctx, key, ins, envs, start)
	if err != nil {
		span.RecordError(err)
	}
	span.End()
	if err != nil {
		if p.recordFailure(key) {
			p.logger.Error("lote descartado após falhas repetidas", "conversation", key, "error", err)
			_ = p.buffer.Ack(work, key)
			return false, err
		}
		if rerr := p.buffer.Restore(work, key); rerr != nil {
			p.logger.Error("falha ao devolver o lote ao buffer", "conversation", key, "error", rerr)
		}
		return false, err
	}
	p.clearFailures(key)
	if err := p.buffer.Ack(work, key); err != nil {
		return false, fmt.Errorf("ack do lote: %w", err)
	}
	return true, nil
}

func (p *Processor) handle(ctx context.Context, key string, ins []gobotlib.InboundMessage, envs []Envelope, start time.Time) error {
	res, err := p.bot.HandleBatch(ctx, ins)
	if err != nil {
		return fmt.Errorf("HandleBatch: %w", err)
	}
	// Lock expirado durante o processamento: outra instância pode ter assumido a
	// conversa. Não publica; o lote volta ao buffer e o reprocessamento é
	// idempotente (LastMessageID / PendingReplies). A versão da sessão impede a
	// gravação dupla.
	if p.clock.Now().Sub(start) >= p.lockTTL {
		return fmt.Errorf("%w: o processamento passou do TTL de %s", gobotlib.ErrLockLost, p.lockTTL)
	}
	meta := map[string]string{}
	for k, v := range envs[0].Meta {
		meta[k] = v
	}
	telemetry.Inject(ctx, meta) // o Deliverer continua a partir do span do lote
	for i := range res.Messages {
		m := res.Messages[i]
		payload, err := Envelope{Kind: KindOutbound, Meta: meta, Outbound: &m}.Encode()
		if err != nil {
			return fmt.Errorf("serializar resposta: %w", err)
		}
		if err := p.out.Publish(ctx, key, payload); err != nil {
			return fmt.Errorf("publicar na fila de saída: %w", err)
		}
	}
	return nil
}

func (p *Processor) recordFailure(key string) (drop bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fails[key]++
	if p.fails[key] >= p.maxFails {
		delete(p.fails, key)
		return true
	}
	return false
}

func (p *Processor) clearFailures(key string) {
	p.mu.Lock()
	delete(p.fails, key)
	p.mu.Unlock()
}
