// Package redisstore é o adaptador pronto da gobotlib para Redis. Vive em módulo
// próprio para que a raiz da lib continue sem dependências.
//
// Implementa gobotlib.SessionStore, runtime.Queue, runtime.Locker e
// runtime.Buffer sobre um redis.UniversalClient entregue pela aplicação (o
// adaptador nunca abre conexão sozinho, nem lê variáveis de ambiente).
//
// Uso:
//
//	store, err := redisstore.NewSessionStore(rdb, redisstore.WithPrefix("bot"))
//	queue, err := redisstore.NewQueue(rdb, "inbound")
//	locker, err := redisstore.NewLocker(rdb)
//	buffer, err := redisstore.NewBuffer(rdb)
//
// Requisitos do servidor (arquitetura, seção 8): Redis ≥ 7.2 com AOF ligado
// (appendonly yes), maxmemory-policy noeviction e instância separada do cache.
// WAITAOF só vale para a conexão que fez a escrita; por isso o adaptador envia
// a escrita e o WAITAOF no mesmo pipeline. Redis Cluster não é suportado: os
// scripts tocam chaves de conversas diferentes (buffer:due global).
//
// Privacidade: erros e mensagens nunca carregam a chave da conversa, o texto
// do usuário nem o payload; só a operação e a causa do Redis.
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

// Option configura os componentes do adaptador. Cada option documenta a que
// componentes se aplica; nos demais ela é ignorada.
type Option func(*config)

type config struct {
	prefix         string
	clock          runtime.Clock
	waitAOF        bool
	waitAOFTimeout time.Duration
	dedupTTL       time.Duration
	group          string
	consumer       string
	claimIdle      time.Duration
	block          time.Duration
	count          int64
	maxLen         int64
	recoverAfter   time.Duration
	retryBackoff   time.Duration
}

func defaults() config {
	return config{
		prefix:         "gobot",
		clock:          runtime.SystemClock{},
		waitAOF:        true,
		waitAOFTimeout: 2 * time.Second,
		dedupTTL:       24 * time.Hour,
		group:          "gobot",
		claimIdle:      60 * time.Second,
		block:          2 * time.Second,
		count:          16,
		recoverAfter:   2 * time.Minute,
		retryBackoff:   time.Second,
	}
}

func build(opts []Option) (config, error) {
	c := defaults()
	for _, o := range opts {
		o(&c)
	}
	switch {
	case c.prefix == "":
		return c, fmt.Errorf("%w: prefixo vazio", gobotlib.ErrInvalidConfig)
	case c.clock == nil:
		return c, fmt.Errorf("%w: relógio nulo", gobotlib.ErrInvalidConfig)
	case c.waitAOF && c.waitAOFTimeout <= 0:
		return c, fmt.Errorf("%w: timeout do WAITAOF deve ser positivo", gobotlib.ErrInvalidConfig)
	case c.dedupTTL <= 0:
		return c, fmt.Errorf("%w: TTL de deduplicação deve ser positivo", gobotlib.ErrInvalidConfig)
	case c.group == "":
		return c, fmt.Errorf("%w: grupo de consumidores vazio", gobotlib.ErrInvalidConfig)
	case c.claimIdle <= 0 || c.block <= 0 || c.count <= 0 || c.recoverAfter <= 0 || c.retryBackoff <= 0:
		return c, fmt.Errorf("%w: durações e contagens devem ser positivas", gobotlib.ErrInvalidConfig)
	case c.maxLen < 0:
		return c, fmt.Errorf("%w: limite do stream negativo", gobotlib.ErrInvalidConfig)
	}
	return c, nil
}

// WithPrefix define o prefixo de todas as chaves (padrão "gobot"). Todos.
func WithPrefix(p string) Option { return func(c *config) { c.prefix = p } }

// WithClock define o relógio usado nos vencimentos do Buffer (padrão: relógio
// do sistema). Buffer.
func WithClock(clk runtime.Clock) Option { return func(c *config) { c.clock = clk } }

// WithoutWaitAOF desliga o WAITAOF depois da gravação da fila. Use só em testes
// ou em servidores sem AOF: sem ele, o retorno de Publish não garante
// durabilidade. Queue.
func WithoutWaitAOF() Option { return func(c *config) { c.waitAOF = false } }

// WithWaitAOFTimeout define o timeout do WAITAOF (padrão 2 s). Queue.
func WithWaitAOFTimeout(d time.Duration) Option { return func(c *config) { c.waitAOFTimeout = d } }

// WithDedupTTL define por quanto tempo a chave de deduplicação vale (padrão 24 h). Queue.
func WithDedupTTL(d time.Duration) Option { return func(c *config) { c.dedupTTL = d } }

// WithGroup define o grupo de consumidores (padrão "gobot"). Queue.
func WithGroup(name string) Option { return func(c *config) { c.group = name } }

// WithConsumer define o nome deste consumidor (padrão: aleatório por instância). Queue.
func WithConsumer(name string) Option { return func(c *config) { c.consumer = name } }

// WithClaimIdle define quanto tempo uma entrega sem ack espera antes de ser
// reentregue a algum consumidor (padrão 60 s; deve ser maior que o tempo normal
// de processamento). Queue.
func WithClaimIdle(d time.Duration) Option { return func(c *config) { c.claimIdle = d } }

// WithBlock define por quanto tempo cada leitura bloqueia no servidor (padrão
// 2 s). Também é o atraso máximo para o Consume notar o cancelamento. Queue.
func WithBlock(d time.Duration) Option { return func(c *config) { c.block = d } }

// WithBatchSize define quantas entradas cada leitura traz (padrão 16). Queue.
func WithBatchSize(n int64) Option { return func(c *config) { c.count = n } }

// WithMaxLen apara o stream de forma aproximada (MAXLEN ~) a cada gravação.
// Atenção: aparar pode remover entradas ainda pendentes; prefira aparar por
// rotina própria da aplicação. 0 (padrão) desliga. Queue.
func WithMaxLen(n int64) Option { return func(c *config) { c.maxLen = n } }

// WithRecoverAfter define depois de quanto tempo um lote drenado e não
// confirmado volta ao buffer sozinho (padrão 2 min). Buffer.
func WithRecoverAfter(d time.Duration) Option { return func(c *config) { c.recoverAfter = d } }

// WithRetryBackoff define a espera do Consume depois de uma falha transitória
// do Redis (padrão 1 s). Queue.
func WithRetryBackoff(d time.Duration) Option { return func(c *config) { c.retryBackoff = d } }

func (c config) key(parts ...string) string { return c.prefix + ":" + strings.Join(parts, ":") }

// wrap embrulha o erro do Redis: cancelamento de contexto passa direto, erros
// de conexão, timeout e de servidor ocupado são transitórios (Retryable).
func wrap(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	e := fmt.Errorf("redisstore: %s: %w", op, err)
	if ctx.Err() != nil {
		return e
	}
	if transient(err) {
		return gobotlib.MarkRetryable(e)
	}
	return e
}

func transient(err error) bool {
	var re redis.Error
	if errors.As(err, &re) {
		m := err.Error()
		for _, p := range []string{"LOADING", "BUSY", "TRYAGAIN", "MASTERDOWN", "CLUSTERDOWN", "READONLY"} {
			if strings.HasPrefix(m, p) {
				return true
			}
		}
		return false
	}
	return true
}

func needClient(rdb redis.UniversalClient) error {
	if rdb == nil {
		return fmt.Errorf("%w: cliente Redis nulo", gobotlib.ErrInvalidConfig)
	}
	return nil
}
