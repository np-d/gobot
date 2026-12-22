package gobotlibtest

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/np-d/gobotlib/runtime"
)

// Queue é o fake em memória de runtime.Queue: deduplica no PublishUnique, entrega
// cada envelope a algum consumidor e reentrega o que não teve ack. Não garante ordem.
type Queue struct {
	failer
	mu      sync.Mutex
	items   []queueItem
	dedup   map[string]struct{}
	seq     int
	wake    chan struct{}
	acked   int
	redeliv int
}

type queueItem struct {
	id       string
	key      string
	payload  []byte
	attempts int
}

// NewQueue cria a fila.
func NewQueue() *Queue { return &Queue{dedup: map[string]struct{}{}, wake: make(chan struct{})} }

// FailNext faz as próximas n publicações devolverem err.
func (q *Queue) FailNext(n int, err error) { q.fail(n, err) }

func (q *Queue) notify() {
	close(q.wake)
	q.wake = make(chan struct{})
}

func (q *Queue) push(key string, payload []byte) {
	q.seq++
	q.items = append(q.items, queueItem{id: strconv.Itoa(q.seq), key: key, payload: payload})
	q.notify()
}

// PublishUnique implementa runtime.Queue.
func (q *Queue) PublishUnique(_ context.Context, dedupKey, partitionKey string, payload []byte) (bool, error) {
	if err := q.take(); err != nil {
		return false, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if _, dup := q.dedup[dedupKey]; dup {
		return false, nil
	}
	q.dedup[dedupKey] = struct{}{}
	q.push(partitionKey, slices.Clone(payload))
	return true, nil
}

// Publish implementa runtime.Queue.
func (q *Queue) Publish(_ context.Context, partitionKey string, payload []byte) error {
	if err := q.take(); err != nil {
		return err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	q.push(partitionKey, slices.Clone(payload))
	return nil
}

// Consume implementa runtime.Queue. Retorna nil quando o contexto é cancelado.
func (q *Queue) Consume(ctx context.Context, h func(context.Context, runtime.Envelope) error) error {
	for {
		it, ok := q.next(ctx)
		if !ok {
			return nil
		}
		env, err := runtime.DecodeEnvelope(it.payload)
		if err != nil {
			continue // payload envenenado: descartado
		}
		env.ID = it.id
		if err := h(ctx, env); err != nil {
			q.mu.Lock()
			it.attempts++
			q.redeliv++
			q.items = append(q.items, it) // sem ack: reentrega (sem garantia de ordem)
			q.notify()
			q.mu.Unlock()
			continue
		}
		q.mu.Lock()
		q.acked++
		q.mu.Unlock()
	}
}

func (q *Queue) next(ctx context.Context) (queueItem, bool) {
	for {
		q.mu.Lock()
		if ctx.Err() != nil {
			q.mu.Unlock()
			return queueItem{}, false
		}
		if len(q.items) > 0 {
			it := q.items[0]
			q.items = q.items[1:]
			q.mu.Unlock()
			return it, true
		}
		w := q.wake
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return queueItem{}, false
		case <-w:
		}
	}
}

// Len devolve quantos envelopes aguardam consumo.
func (q *Queue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.items)
}

// WaitLen bloqueia, sem relógio, até haver ao menos n envelopes aguardando
// consumo. Um teste que nunca chega lá fica preso até o timeout do `go test`.
func (q *Queue) WaitLen(n int) {
	for {
		q.mu.Lock()
		if len(q.items) >= n {
			q.mu.Unlock()
			return
		}
		w := q.wake
		q.mu.Unlock()
		<-w
	}
}

// Acked devolve quantos envelopes tiveram ack.
func (q *Queue) Acked() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.acked
}

// Redeliveries devolve quantas reentregas ocorreram.
func (q *Queue) Redeliveries() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.redeliv
}

// PopAll remove e devolve os envelopes que aguardam consumo (para testes que
// leem a fila sem um consumidor).
func (q *Queue) PopAll() []runtime.Envelope {
	q.mu.Lock()
	defer q.mu.Unlock()
	var out []runtime.Envelope
	for _, it := range q.items {
		if env, err := runtime.DecodeEnvelope(it.payload); err == nil {
			env.ID = it.id
			out = append(out, env)
		}
	}
	q.items = nil
	return out
}

// Locker é o fake em memória de runtime.Locker, com TTL pelo relógio.
type Locker struct {
	failer
	mu    sync.Mutex
	clock runtime.Clock
	locks map[string]lockState
	seq   int
}

type lockState struct {
	token   int
	expires time.Time
}

// NewLocker cria o locker.
func NewLocker(clock runtime.Clock) *Locker {
	return &Locker{clock: clock, locks: map[string]lockState{}}
}

// FailNext faz as próximas n chamadas de TryLock devolverem err.
func (l *Locker) FailNext(n int, err error) { l.fail(n, err) }

// TryLock implementa runtime.Locker.
func (l *Locker) TryLock(_ context.Context, key string, ttl time.Duration) (func(context.Context) error, bool, error) {
	if err := l.take(); err != nil {
		return nil, false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.clock.Now()
	if cur, held := l.locks[key]; held && now.Before(cur.expires) {
		return nil, false, nil
	}
	l.seq++
	token := l.seq
	l.locks[key] = lockState{token: token, expires: now.Add(ttl)}
	unlock := func(context.Context) error {
		l.mu.Lock()
		defer l.mu.Unlock()
		if cur, ok := l.locks[key]; ok && cur.token == token {
			delete(l.locks, key)
		}
		return nil
	}
	return unlock, true, nil
}

// Held informa se a chave está travada (e não expirada).
func (l *Locker) Held(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cur, ok := l.locks[key]
	return ok && l.clock.Now().Before(cur.expires)
}

// Buffer é o fake em memória de runtime.Buffer.
type Buffer struct {
	failer
	mu         sync.Mutex
	lists      map[string][]runtime.Envelope
	due        map[string]time.Time
	processing map[string][]runtime.Envelope
	wake       chan struct{}
}

// NewBuffer cria o buffer.
func NewBuffer() *Buffer {
	return &Buffer{lists: map[string][]runtime.Envelope{}, due: map[string]time.Time{}, processing: map[string][]runtime.Envelope{}, wake: make(chan struct{})}
}

// WaitPending bloqueia, sem relógio, até a conversa ter lote pendente.
func (b *Buffer) WaitPending(key string) {
	for {
		b.mu.Lock()
		if len(b.lists[key]) > 0 {
			b.mu.Unlock()
			return
		}
		w := b.wake
		b.mu.Unlock()
		<-w
	}
}

// FailNext faz as próximas n chamadas de Add devolverem err.
func (b *Buffer) FailNext(n int, err error) { b.fail(n, err) }

// Add implementa runtime.Buffer.
func (b *Buffer) Add(_ context.Context, key string, env runtime.Envelope, dueAt time.Time) error {
	if err := b.take(); err != nil {
		return err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lists[key] = append(b.lists[key], env)
	if cur, ok := b.due[key]; !ok || dueAt.After(cur) {
		b.due[key] = dueAt
	}
	close(b.wake)
	b.wake = make(chan struct{})
	return nil
}

// Pending implementa runtime.Buffer.
func (b *Buffer) Pending(_ context.Context, key string) (runtime.PendingBatch, bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := b.lists[key]
	if len(l) == 0 {
		return runtime.PendingBatch{}, false, nil
	}
	return runtime.PendingBatch{DueAt: b.due[key], FirstAt: l[0].ReceivedAt, Count: len(l)}, true, nil
}

// Due implementa runtime.Buffer.
func (b *Buffer) Due(_ context.Context, now time.Time, limit int) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var keys []string
	for k, d := range b.due {
		if !d.After(now) && len(b.lists[k]) > 0 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if !b.due[keys[i]].Equal(b.due[keys[j]]) {
			return b.due[keys[i]].Before(b.due[keys[j]])
		}
		return keys[i] < keys[j]
	})
	if limit > 0 && len(keys) > limit {
		keys = keys[:limit]
	}
	return keys, nil
}

// Drain implementa runtime.Buffer: o lote fica em processamento até Ack.
func (b *Buffer) Drain(_ context.Context, key string) ([]runtime.Envelope, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	batch := append(slices.Clone(b.processing[key]), b.lists[key]...)
	delete(b.lists, key)
	delete(b.due, key)
	if len(batch) > 0 {
		b.processing[key] = batch
	}
	return slices.Clone(batch), nil
}

// Ack implementa runtime.Buffer.
func (b *Buffer) Ack(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.processing, key)
	return nil
}

// Restore implementa runtime.Buffer.
func (b *Buffer) Restore(_ context.Context, key string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p := b.processing[key]; len(p) > 0 {
		b.lists[key] = append(slices.Clone(p), b.lists[key]...)
		b.due[key] = time.Time{} // já vencido
		delete(b.processing, key)
	}
	return nil
}

// Processing devolve quantos envelopes estão drenados e não confirmados.
func (b *Buffer) Processing(key string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.processing[key])
}
