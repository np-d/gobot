package redisstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/np-d/gobotlib"
)

// saveScript grava só se a versão armazenada for igual à esperada.
// KEYS[1]=sessão; ARGV[1]=versão esperada, ARGV[2]=JSON, ARGV[3]=TTL em ms (0 = sem TTL).
const saveScript = `
local cur = redis.call('HGET', KEYS[1], 'v')
if cur == false then cur = 0 else cur = tonumber(cur) end
if cur ~= tonumber(ARGV[1]) then return 0 end
redis.call('HSET', KEYS[1], 'v', cur + 1, 'd', ARGV[2])
if tonumber(ARGV[3]) > 0 then redis.call('PEXPIRE', KEYS[1], ARGV[3]) else redis.call('PERSIST', KEYS[1]) end
return 1
`

// SessionStore implementa gobotlib.SessionStore com um hash por conversa
// (campos v = versão e d = JSON) e controle de versão por script Lua.
type SessionStore struct {
	rdb redis.UniversalClient
	cfg config
}

// NewSessionStore cria o store. Options: WithPrefix.
func NewSessionStore(rdb redis.UniversalClient, opts ...Option) (*SessionStore, error) {
	if err := needClient(rdb); err != nil {
		return nil, err
	}
	cfg, err := build(opts)
	if err != nil {
		return nil, err
	}
	return &SessionStore{rdb: rdb, cfg: cfg}, nil
}

func (s *SessionStore) key(conv string) string { return s.cfg.key("session", conv) }

// Get implementa gobotlib.SessionStore.
func (s *SessionStore) Get(ctx context.Context, conversationKey string) (gobotlib.Session, bool, error) {
	m, err := s.rdb.HGetAll(ctx, s.key(conversationKey)).Result()
	if err != nil {
		return gobotlib.Session{}, false, wrap(ctx, "ler sessão", err)
	}
	if len(m) == 0 {
		return gobotlib.Session{}, false, nil
	}
	var sess gobotlib.Session
	if err := json.Unmarshal([]byte(m["d"]), &sess); err != nil {
		return gobotlib.Session{}, false, fmt.Errorf("redisstore: sessão armazenada inválida: %w", err)
	}
	var v int64
	if _, err := fmt.Sscan(m["v"], &v); err != nil {
		return gobotlib.Session{}, false, fmt.Errorf("redisstore: versão da sessão inválida: %w", err)
	}
	sess.Version = v
	return sess, true, nil
}

// Save implementa gobotlib.SessionStore (concorrência otimista + TTL).
func (s *SessionStore) Save(ctx context.Context, sess *gobotlib.Session, ttl time.Duration) error {
	if sess == nil {
		return fmt.Errorf("%w: sessão nula", gobotlib.ErrInvalidConfig)
	}
	cp := *sess
	cp.Version = sess.Version + 1
	data, err := json.Marshal(&cp)
	if err != nil {
		return fmt.Errorf("redisstore: serializar sessão: %w", err)
	}
	ms := ttl.Milliseconds()
	if ms < 0 {
		ms = 0
	}
	res, err := s.rdb.Eval(ctx, saveScript, []string{s.key(sess.ConversationKey)}, sess.Version, data, ms).Int()
	if err != nil {
		return wrap(ctx, "gravar sessão", err)
	}
	if res != 1 {
		return fmt.Errorf("redisstore: gravar sessão: %w", gobotlib.ErrVersionConflict)
	}
	sess.Version++
	return nil
}

// Delete implementa gobotlib.SessionStore; é idempotente.
func (s *SessionStore) Delete(ctx context.Context, conversationKey string) error {
	if err := s.rdb.Del(ctx, s.key(conversationKey)).Err(); err != nil && !errors.Is(err, redis.Nil) {
		return wrap(ctx, "apagar sessão", err)
	}
	return nil
}

var _ gobotlib.SessionStore = (*SessionStore)(nil)
