package redisstore

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/runtime"
)

// publishUniqueScript grava de forma atômica a marca de deduplicação e a
// entrada do stream. Na duplicata renova o TTL da marca: é uma escrita da
// mesma conexão, o que faz o WAITAOF seguinte esperar a durabilidade da
// gravação anterior.
// KEYS[1]=dedup, KEYS[2]=stream; ARGV[1]=TTL s, ARGV[2]=MAXLEN (0=sem), ARGV[3]=partição, ARGV[4]=payload.
const publishUniqueScript = `
if redis.call('SET', KEYS[1], '1', 'NX', 'EX', ARGV[1]) then
  if tonumber(ARGV[2]) > 0 then
    return redis.call('XADD', KEYS[2], 'MAXLEN', '~', ARGV[2], '*', 'p', ARGV[3], 'd', ARGV[4])
  end
  return redis.call('XADD', KEYS[2], '*', 'p', ARGV[3], 'd', ARGV[4])
end
redis.call('EXPIRE', KEYS[1], ARGV[1])
return false
`

// Queue implementa runtime.Queue sobre um Redis Stream com consumer group.
type Queue struct {
	rdb    redis.UniversalClient
	cfg    config
	stream string
}

// NewQueue cria a fila sobre o stream prefixo:stream:{name}. Options:
// WithPrefix, WithoutWaitAOF, WithWaitAOFTimeout, WithDedupTTL, WithGroup,
// WithConsumer, WithClaimIdle, WithBlock, WithBatchSize, WithMaxLen e
// WithRetryBackoff.
func NewQueue(rdb redis.UniversalClient, name string, opts ...Option) (*Queue, error) {
	if err := needClient(rdb); err != nil {
		return nil, err
	}
	if name == "" {
		return nil, fmt.Errorf("%w: nome da fila vazio", gobotlib.ErrInvalidConfig)
	}
	cfg, err := build(opts)
	if err != nil {
		return nil, err
	}
	if cfg.consumer == "" {
		t, err := token()
		if err != nil {
			return nil, err
		}
		cfg.consumer = t
	}
	return &Queue{rdb: rdb, cfg: cfg, stream: cfg.key("stream", name)}, nil
}

// Stream devolve a chave do stream (útil para trim e inspeção pela aplicação).
func (q *Queue) Stream() string { return q.stream }

// PublishUnique implementa runtime.Queue: XADD atômico com a deduplicação e,
// por padrão, WAITAOF 1 0. Sem erro significa gravação durável.
func (q *Queue) PublishUnique(ctx context.Context, dedupKey, partitionKey string, payload []byte) (bool, error) {
	if dedupKey == "" {
		return false, fmt.Errorf("%w: chave de deduplicação vazia", gobotlib.ErrInvalidConfig)
	}
	cmds, err := q.pipeline(ctx, func(p redis.Pipeliner) {
		p.Eval(ctx, publishUniqueScript, []string{q.cfg.key("dedup", dedupKey), q.stream},
			int64(q.cfg.dedupTTL/time.Second), q.cfg.maxLen, partitionKey, payload)
	})
	if err != nil {
		return false, wrap(ctx, "publicar", err)
	}
	if err := cmds[0].Err(); err != nil {
		if errors.Is(err, redis.Nil) {
			return false, q.checkAOF(ctx, cmds)
		}
		return false, wrap(ctx, "publicar", err)
	}
	return true, q.checkAOF(ctx, cmds)
}

// Publish implementa runtime.Queue: XADD sem deduplicação.
func (q *Queue) Publish(ctx context.Context, partitionKey string, payload []byte) error {
	cmds, err := q.pipeline(ctx, func(p redis.Pipeliner) {
		a := &redis.XAddArgs{Stream: q.stream, Values: map[string]any{"p": partitionKey, "d": payload}}
		if q.cfg.maxLen > 0 {
			a.MaxLen, a.Approx = q.cfg.maxLen, true
		}
		p.XAdd(ctx, a)
	})
	if err != nil {
		return wrap(ctx, "publicar", err)
	}
	if err := cmds[0].Err(); err != nil {
		return wrap(ctx, "publicar", err)
	}
	return q.checkAOF(ctx, cmds)
}

// pipeline roda a escrita e o WAITAOF na mesma conexão. O erro redis.Nil de
// um comando não derruba o pipeline: quem chama inspeciona cada comando.
func (q *Queue) pipeline(ctx context.Context, write func(redis.Pipeliner)) ([]redis.Cmder, error) {
	cmds, err := q.rdb.Pipelined(ctx, func(p redis.Pipeliner) error {
		write(p)
		if q.cfg.waitAOF {
			p.Do(ctx, "WAITAOF", 1, 0, q.cfg.waitAOFTimeout.Milliseconds())
		}
		return nil
	})
	if err != nil && !errors.Is(err, redis.Nil) {
		// Se só o WAITAOF falhou, a escrita pode ter ocorrido: devolve os
		// comandos para quem chama distinguir.
		if len(cmds) == 0 {
			return nil, err
		}
	}
	if len(cmds) == 0 {
		return nil, fmt.Errorf("redisstore: pipeline vazio")
	}
	return cmds, nil
}

func (q *Queue) checkAOF(ctx context.Context, cmds []redis.Cmder) error {
	if !q.cfg.waitAOF {
		return nil
	}
	c := cmds[len(cmds)-1]
	if err := c.Err(); err != nil {
		if strings.Contains(err.Error(), "appendonly") {
			return fmt.Errorf("redisstore: WAITAOF exige AOF ligado no servidor (appendonly yes): %w", err)
		}
		return wrap(ctx, "esperar fsync (WAITAOF)", err)
	}
	res, ok := c.(*redis.Cmd)
	if !ok {
		return fmt.Errorf("redisstore: resposta inesperada do WAITAOF")
	}
	arr, err := res.Slice()
	if err != nil || len(arr) < 1 {
		return fmt.Errorf("redisstore: resposta inválida do WAITAOF")
	}
	if n, _ := arr[0].(int64); n < 1 {
		return gobotlib.MarkRetryable(errors.New("redisstore: gravação não confirmada no AOF (WAITAOF)"))
	}
	return nil
}

// Consume implementa runtime.Queue: lê pelo consumer group, entrega cada
// envelope ao handler e confirma (XACK) só quando ele devolve nil. Entradas
// sem ack por mais de WithClaimIdle são reentregues (XAUTOCLAIM) a este ou a
// outro consumidor. Bloqueia até o contexto acabar e então retorna nil.
func (q *Queue) Consume(ctx context.Context, h func(context.Context, runtime.Envelope) error) error {
	if h == nil {
		return fmt.Errorf("%w: handler nulo", gobotlib.ErrInvalidConfig)
	}
	for ctx.Err() == nil {
		err := q.ensureGroup(ctx)
		if err == nil {
			err = q.loopOnce(ctx, h)
		}
		if err == nil || ctx.Err() != nil {
			continue
		}
		if !gobotlib.IsRetryable(err) {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(q.cfg.retryBackoff):
		}
	}
	return nil
}

func (q *Queue) ensureGroup(ctx context.Context) error {
	err := q.rdb.XGroupCreateMkStream(ctx, q.stream, q.cfg.group, "0").Err()
	if err != nil && !strings.HasPrefix(err.Error(), "BUSYGROUP") {
		return wrap(ctx, "criar grupo", err)
	}
	return nil
}

func (q *Queue) loopOnce(ctx context.Context, h func(context.Context, runtime.Envelope) error) error {
	claimed, _, err := q.rdb.XAutoClaim(ctx, &redis.XAutoClaimArgs{
		Stream: q.stream, Group: q.cfg.group, Consumer: q.cfg.consumer,
		MinIdle: q.cfg.claimIdle, Start: "0-0", Count: q.cfg.count,
	}).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return q.recoverGroup(ctx, err, "reentregar")
	}
	q.handle(ctx, claimed, h)
	res, err := q.rdb.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: q.cfg.group, Consumer: q.cfg.consumer, Streams: []string{q.stream, ">"},
		Count: q.cfg.count, Block: q.cfg.block,
	}).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil
		}
		return q.recoverGroup(ctx, err, "ler")
	}
	for _, s := range res {
		q.handle(ctx, s.Messages, h)
	}
	return nil
}

// recoverGroup trata NOGROUP (stream apagado) como transitório: o laço recria o grupo.
func (q *Queue) recoverGroup(ctx context.Context, err error, op string) error {
	if strings.HasPrefix(err.Error(), "NOGROUP") {
		return gobotlib.MarkRetryable(fmt.Errorf("redisstore: %s: grupo ausente: %w", op, err))
	}
	return wrap(ctx, op, err)
}

func (q *Queue) handle(ctx context.Context, msgs []redis.XMessage, h func(context.Context, runtime.Envelope) error) {
	for _, m := range msgs {
		if ctx.Err() != nil {
			return
		}
		raw, _ := m.Values["d"].(string)
		env, err := runtime.DecodeEnvelope([]byte(raw))
		if err != nil {
			// Veneno: guarda o payload no stream ":poison" e confirma, para não travar a fila.
			if q.rdb.XAdd(ctx, &redis.XAddArgs{Stream: q.stream + ":poison", Values: map[string]any{"d": raw}}).Err() == nil {
				q.rdb.XAck(ctx, q.stream, q.cfg.group, m.ID)
			}
			continue
		}
		env.ID = m.ID
		if h(ctx, env) == nil {
			// Falha no XACK só causa reentrega, que a idempotência do Bot absorve.
			q.rdb.XAck(ctx, q.stream, q.cfg.group, m.ID)
		}
	}
}

var _ runtime.Queue = (*Queue)(nil)
