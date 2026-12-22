//go:build integration

package redisstore_test

import (
	"context"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/adapters/redis"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/runtime"
)

var itSeq atomic.Int64

// Teste de integração contra um Redis real (≥ 7.2, com AOF). Só roda se
// GOBOT_REDIS_ADDR estiver definida (variável lida apenas aqui, no teste), ex.:
//
//	docker run -d -p 16379:6379 redis:8 redis-server --appendonly yes
//	GOBOT_REDIS_ADDR=localhost:16379 go test -run Integration ./...
//
// Cada subteste usa um prefixo único; o WAITAOF fica ligado.
func realClient(t *testing.T) (redis.UniversalClient, string) {
	t.Helper()
	addr := os.Getenv("GOBOT_REDIS_ADDR")
	if addr == "" {
		t.Skip("GOBOT_REDIS_ADDR não definida: teste de integração ignorado")
	}
	c := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Ping(context.Background()).Err(); err != nil {
		t.Skipf("Redis indisponível: %v", err)
	}
	return c, fmt.Sprintf("it%d_%d", time.Now().UnixNano(), itSeq.Add(1))
}

func TestIntegrationSessionStore(t *testing.T) {
	c, _ := realClient(t)
	n := 0
	gobotlibtest.RunSessionStoreContract(t, func(*gobotlibtest.FakeClock) gobotlib.SessionStore {
		n++
		s, _ := redisstore.NewSessionStore(c, redisstore.WithPrefix(fmt.Sprintf("it%d_%d", time.Now().UnixNano(), n)))
		return s
	}, gobotlibtest.ContractOptions{SkipTTL: true})
}

func TestIntegrationQueue(t *testing.T) {
	c, _ := realClient(t)
	n := 0
	gobotlibtest.RunQueueContract(t, func() runtime.Queue {
		n++
		q, err := redisstore.NewQueue(c, "in", redisstore.WithPrefix(fmt.Sprintf("it%d_%d", time.Now().UnixNano(), n)),
			redisstore.WithBlock(100*time.Millisecond), redisstore.WithClaimIdle(200*time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		return q
	})
}

func TestIntegrationLocker(t *testing.T) {
	c, _ := realClient(t)
	n := 0
	gobotlibtest.RunLockerContract(t, func(*gobotlibtest.FakeClock) runtime.Locker {
		n++
		l, _ := redisstore.NewLocker(c, redisstore.WithPrefix(fmt.Sprintf("it%d_%d", time.Now().UnixNano(), n)))
		return l
	}, gobotlibtest.ContractOptions{SkipTTL: true})
}

func TestIntegrationBuffer(t *testing.T) {
	c, _ := realClient(t)
	n := 0
	gobotlibtest.RunBufferContract(t, func() runtime.Buffer {
		n++
		b, _ := redisstore.NewBuffer(c, redisstore.WithPrefix(fmt.Sprintf("it%d_%d", time.Now().UnixNano(), n)))
		return b
	})
}
