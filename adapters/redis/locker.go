package redisstore

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/runtime"
)

// unlockScript só apaga o lock se o token ainda for o do dono.
const unlockScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end
return 0
`

// Locker implementa runtime.Locker com SET NX PX e token de dono.
type Locker struct {
	rdb redis.UniversalClient
	cfg config
}

// NewLocker cria o locker. Options: WithPrefix.
func NewLocker(rdb redis.UniversalClient, opts ...Option) (*Locker, error) {
	if err := needClient(rdb); err != nil {
		return nil, err
	}
	cfg, err := build(opts)
	if err != nil {
		return nil, err
	}
	return &Locker{rdb: rdb, cfg: cfg}, nil
}

func token() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("redisstore: gerar token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// TryLock implementa runtime.Locker. O unlock só libera o lock do próprio dono
// e pode ser chamado mais de uma vez.
func (l *Locker) TryLock(ctx context.Context, key string, ttl time.Duration) (func(context.Context) error, bool, error) {
	if ttl <= 0 {
		return nil, false, fmt.Errorf("%w: TTL do lock deve ser positivo", gobotlib.ErrInvalidConfig)
	}
	tok, err := token()
	if err != nil {
		return nil, false, err
	}
	k := l.cfg.key("lock", key)
	ok, err := l.rdb.SetNX(ctx, k, tok, ttl).Result()
	if err != nil {
		return nil, false, wrap(ctx, "travar", err)
	}
	if !ok {
		return nil, false, nil
	}
	var once sync.Once
	unlock := func(ctx context.Context) error {
		var uerr error
		once.Do(func() {
			if err := l.rdb.Eval(ctx, unlockScript, []string{k}, tok).Err(); err != nil && err != redis.Nil {
				uerr = wrap(ctx, "destravar", err)
			}
		})
		return uerr
	}
	return unlock, true, nil
}

var _ runtime.Locker = (*Locker)(nil)
