package redisstore

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/runtime"
)

// addScript acrescenta o envelope e só estende o vencimento (ZADD GT cria o
// membro se ele não existe).
// KEYS[1]=lista, KEYS[2]=due; ARGV[1]=envelope, ARGV[2]=vencimento ms, ARGV[3]=conversa.
const addScript = `
redis.call('RPUSH', KEYS[1], ARGV[1])
redis.call('ZADD', KEYS[2], 'GT', ARGV[2], ARGV[3])
return 1
`

// drainScript move o lote para "em processamento". Se já havia lote em
// processamento (Ack nunca chegou), os dois são unidos, na ordem.
// KEYS: lista, processing, due, procdue; ARGV[1]=conversa, ARGV[2]=prazo de recuperação ms.
const drainScript = `
local old = redis.call('LRANGE', KEYS[2], 0, -1)
local new = redis.call('LRANGE', KEYS[1], 0, -1)
if #old == 0 and #new == 0 then
  redis.call('ZREM', KEYS[3], ARGV[1])
  return {}
end
local all = {}
for _, v in ipairs(old) do all[#all + 1] = v end
for _, v in ipairs(new) do all[#all + 1] = v end
redis.call('DEL', KEYS[2], KEYS[1])
for _, v in ipairs(all) do redis.call('RPUSH', KEYS[2], v) end
redis.call('ZREM', KEYS[3], ARGV[1])
redis.call('ZADD', KEYS[4], ARGV[2], ARGV[1])
return all
`

// restoreScript devolve o lote em processamento à frente da lista e o deixa vencido.
// KEYS: lista, processing, due, procdue; ARGV[1]=conversa.
const restoreScript = `
local items = redis.call('LRANGE', KEYS[2], 0, -1)
if #items == 0 then
  redis.call('ZREM', KEYS[4], ARGV[1])
  return 0
end
for i = #items, 1, -1 do redis.call('LPUSH', KEYS[1], items[i]) end
redis.call('DEL', KEYS[2])
redis.call('ZREM', KEYS[4], ARGV[1])
redis.call('ZADD', KEYS[3], 0, ARGV[1])
return #items
`

// Buffer implementa runtime.Buffer: uma lista por conversa, um sorted set de
// vencimentos, a lista "em processamento" e um sorted set com o prazo de
// recuperação dos lotes drenados e não confirmados.
type Buffer struct {
	rdb redis.UniversalClient
	cfg config
}

// NewBuffer cria o buffer. Options: WithPrefix, WithClock, WithRecoverAfter.
func NewBuffer(rdb redis.UniversalClient, opts ...Option) (*Buffer, error) {
	if err := needClient(rdb); err != nil {
		return nil, err
	}
	cfg, err := build(opts)
	if err != nil {
		return nil, err
	}
	return &Buffer{rdb: rdb, cfg: cfg}, nil
}

func (b *Buffer) list(conv string) []string {
	return []string{b.cfg.key("buf", "list", conv), b.cfg.key("buf", "proc", conv), b.cfg.key("buf", "due"), b.cfg.key("buf", "procdue")}
}

// Add implementa runtime.Buffer.
func (b *Buffer) Add(ctx context.Context, conversationKey string, env runtime.Envelope, dueAt time.Time) error {
	data, err := env.Encode()
	if err != nil {
		return fmt.Errorf("redisstore: serializar envelope: %w", err)
	}
	k := b.list(conversationKey)
	if err := b.rdb.Eval(ctx, addScript, []string{k[0], k[2]}, data, dueAt.UnixMilli(), conversationKey).Err(); err != nil {
		return wrap(ctx, "adicionar ao buffer", err)
	}
	return nil
}

// Pending implementa runtime.Buffer.
func (b *Buffer) Pending(ctx context.Context, conversationKey string) (runtime.PendingBatch, bool, error) {
	k := b.list(conversationKey)
	var n *redis.IntCmd
	var first *redis.StringCmd
	var due *redis.FloatCmd
	_, err := b.rdb.Pipelined(ctx, func(p redis.Pipeliner) error {
		n = p.LLen(ctx, k[0])
		first = p.LIndex(ctx, k[0], 0)
		due = p.ZScore(ctx, k[2], conversationKey)
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		return runtime.PendingBatch{}, false, wrap(ctx, "ler lote pendente", err)
	}
	if n.Val() == 0 {
		return runtime.PendingBatch{}, false, nil
	}
	env, err := runtime.DecodeEnvelope([]byte(first.Val()))
	if err != nil {
		return runtime.PendingBatch{}, false, err
	}
	return runtime.PendingBatch{
		DueAt:   time.UnixMilli(int64(due.Val())).UTC(),
		FirstAt: env.ReceivedAt,
		Count:   int(n.Val()),
	}, true, nil
}

// Due implementa runtime.Buffer. Antes de listar, devolve ao buffer os lotes
// drenados que passaram do prazo sem Ack (queda do processo entre Drain e Ack).
func (b *Buffer) Due(ctx context.Context, now time.Time, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	if err := b.recoverStale(ctx, now); err != nil {
		return nil, err
	}
	out, err := b.rdb.ZRangeByScore(ctx, b.cfg.key("buf", "due"), &redis.ZRangeBy{
		Min: "-inf", Max: fmt.Sprint(now.UnixMilli()), Count: int64(limit),
	}).Result()
	if err != nil {
		return nil, wrap(ctx, "listar vencidos", err)
	}
	return out, nil
}

func (b *Buffer) recoverStale(ctx context.Context, now time.Time) error {
	stale, err := b.rdb.ZRangeByScore(ctx, b.cfg.key("buf", "procdue"), &redis.ZRangeBy{
		Min: "-inf", Max: fmt.Sprint(now.UnixMilli()), Count: 100,
	}).Result()
	if err != nil {
		return wrap(ctx, "listar lotes não confirmados", err)
	}
	for _, conv := range stale {
		if err := b.Restore(ctx, conv); err != nil {
			return err
		}
	}
	return nil
}

// Drain implementa runtime.Buffer.
func (b *Buffer) Drain(ctx context.Context, conversationKey string) ([]runtime.Envelope, error) {
	recoverAt := b.cfg.clock.Now().Add(b.cfg.recoverAfter).UnixMilli()
	raw, err := b.rdb.Eval(ctx, drainScript, b.list(conversationKey), conversationKey, recoverAt).StringSlice()
	if err != nil {
		return nil, wrap(ctx, "drenar buffer", err)
	}
	out := make([]runtime.Envelope, 0, len(raw))
	for _, s := range raw {
		env, err := runtime.DecodeEnvelope([]byte(s))
		if err != nil {
			return nil, err
		}
		out = append(out, env)
	}
	return out, nil
}

// Ack implementa runtime.Buffer.
func (b *Buffer) Ack(ctx context.Context, conversationKey string) error {
	k := b.list(conversationKey)
	_, err := b.rdb.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.Del(ctx, k[1])
		p.ZRem(ctx, k[3], conversationKey)
		return nil
	})
	return wrap(ctx, "confirmar lote", err)
}

// Restore implementa runtime.Buffer.
func (b *Buffer) Restore(ctx context.Context, conversationKey string) error {
	err := b.rdb.Eval(ctx, restoreScript, b.list(conversationKey), conversationKey).Err()
	if errors.Is(err, redis.Nil) {
		err = nil
	}
	return wrap(ctx, "restaurar lote", err)
}

var _ runtime.Buffer = (*Buffer)(nil)

var _ = gobotlib.ErrInvalidConfig
