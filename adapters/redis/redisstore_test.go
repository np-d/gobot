package redisstore_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/alicebob/miniredis/v2/server"
	"github.com/redis/go-redis/v9"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/adapters/redis"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/runtime"
)

func newMini(t *testing.T) (*miniredis.Miniredis, redis.UniversalClient) {
	t.Helper()
	m := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: m.Addr(), Protocol: 2})
	t.Cleanup(func() { _ = c.Close() })
	return m, c
}

func fast() []redisstore.Option {
	return []redisstore.Option{
		redisstore.WithoutWaitAOF(), redisstore.WithBlock(30 * time.Millisecond),
		redisstore.WithClaimIdle(80 * time.Millisecond), redisstore.WithRetryBackoff(10 * time.Millisecond),
	}
}

func TestSessionStoreContract(t *testing.T) {
	gobotlibtest.RunSessionStoreContract(t, func(*gobotlibtest.FakeClock) gobotlib.SessionStore {
		_, c := newMini(t)
		s, err := redisstore.NewSessionStore(c)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}, gobotlibtest.ContractOptions{SkipTTL: true})
}

func TestQueueContract(t *testing.T) {
	gobotlibtest.RunQueueContract(t, func() runtime.Queue {
		_, c := newMini(t)
		q, err := redisstore.NewQueue(c, "in", fast()...)
		if err != nil {
			t.Fatal(err)
		}
		return q
	})
}

func TestLockerContract(t *testing.T) {
	gobotlibtest.RunLockerContract(t, func(*gobotlibtest.FakeClock) runtime.Locker {
		_, c := newMini(t)
		l, err := redisstore.NewLocker(c)
		if err != nil {
			t.Fatal(err)
		}
		return l
	}, gobotlibtest.ContractOptions{SkipTTL: true})
}

func TestBufferContract(t *testing.T) {
	gobotlibtest.RunBufferContract(t, func() runtime.Buffer {
		_, c := newMini(t)
		b, err := redisstore.NewBuffer(c)
		if err != nil {
			t.Fatal(err)
		}
		return b
	})
}

func TestSessionTTLAndRoundTrip(t *testing.T) {
	m, c := newMini(t)
	s, _ := redisstore.NewSessionStore(c, redisstore.WithPrefix("x"))
	ctx := context.Background()
	sess := gobotlib.Session{
		ConversationKey: "k", FlowName: "f", Draft: []byte(`{"a":1}`), FilledFields: []string{"a"},
		PendingReplies: []gobotlib.OutboundMessage{
			{ID: "m1:0", To: "u", Body: gobotlib.OutboundText{Body: "oi"}},
			{ID: "m1:1", To: "u", Body: gobotlib.OutboundButtons{Body: "x", Buttons: []gobotlib.Button{{ID: "a", Title: "A"}}}},
		},
	}
	if err := s.Save(ctx, &sess, 10*time.Minute); err != nil {
		t.Fatal(err)
	}
	got, ok, err := s.Get(ctx, "k")
	if err != nil || !ok || len(got.PendingReplies) != 2 || got.PendingReplies[1].Body.Kind() != "buttons" {
		t.Fatalf("got=%+v ok=%v err=%v", got, ok, err)
	}
	if ttl := m.TTL("x:session:k"); ttl != 10*time.Minute {
		t.Fatalf("ttl = %v", ttl)
	}
	m.FastForward(11 * time.Minute)
	if _, ok, _ := s.Get(ctx, "k"); ok {
		t.Fatal("a sessão deveria ter expirado")
	}
	again := gobotlib.Session{ConversationKey: "k"}
	if err := s.Save(ctx, &again, 0); err != nil {
		t.Fatal(err)
	}
	if m.TTL("x:session:k") != 0 {
		t.Fatal("ttl 0 não deveria expirar")
	}
	if err := s.Save(ctx, nil, time.Hour); err == nil {
		t.Fatal("sessão nula")
	}
}

func TestSessionErrors(t *testing.T) {
	m, c := newMini(t)
	s, _ := redisstore.NewSessionStore(c)
	ctx := context.Background()
	m.HSet("gobot:session:bad", "d", "{", "v", "1")
	if _, _, err := s.Get(ctx, "bad"); err == nil {
		t.Fatal("JSON inválido")
	}
	m.HSet("gobot:session:badv", "d", "{}", "v", "x")
	if _, _, err := s.Get(ctx, "badv"); err == nil {
		t.Fatal("versão inválida")
	}
	m.Close()
	sess := gobotlib.Session{ConversationKey: "k"}
	for name, err := range map[string]error{
		"Save":   s.Save(ctx, &sess, time.Hour),
		"Delete": s.Delete(ctx, "k"),
		"Get":    func() error { _, _, e := s.Get(ctx, "k"); return e }(),
	} {
		if err == nil || !gobotlib.IsRetryable(err) {
			t.Errorf("%s: erro de conexão deveria ser retryable: %v", name, err)
		}
	}
}

func TestLockerExpiry(t *testing.T) {
	m, c := newMini(t)
	l, _ := redisstore.NewLocker(c)
	ctx := context.Background()
	oldUnlock, ok, _ := l.TryLock(ctx, "k", time.Minute)
	if !ok {
		t.Fatal("lock")
	}
	m.FastForward(2 * time.Minute)
	newUnlock, ok, _ := l.TryLock(ctx, "k", time.Minute)
	if !ok {
		t.Fatal("depois do TTL o lock deve poder ser tomado")
	}
	if err := oldUnlock(ctx); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := l.TryLock(ctx, "k", time.Minute); ok {
		t.Fatal("o unlock antigo liberou o lock do novo dono")
	}
	_ = newUnlock(ctx)
	if _, _, err := l.TryLock(ctx, "k", 0); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Fatalf("ttl 0: %v", err)
	}
	m.Close()
	if _, _, err := l.TryLock(ctx, "z", time.Minute); !gobotlib.IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
}

func env(id string, at time.Time) runtime.Envelope {
	in := gobotlib.InboundMessage{ID: id, Channel: "c", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: id}}
	return runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in, ReceivedAt: at}
}

func TestBufferRecoversUnackedBatch(t *testing.T) {
	_, c := newMini(t)
	clk := gobotlibtest.NewFakeClock()
	b, _ := redisstore.NewBuffer(c, redisstore.WithClock(clk), redisstore.WithRecoverAfter(time.Minute))
	ctx := context.Background()
	_ = b.Add(ctx, "k", env("m1", clk.Now()), clk.Now())
	got, err := b.Drain(ctx, "k")
	if err != nil || len(got) != 1 {
		t.Fatalf("drain %v %v", got, err)
	}
	if due, _ := b.Due(ctx, clk.Now().Add(30*time.Second), 10); len(due) != 0 {
		t.Fatalf("antes do prazo nada volta: %v", due)
	}
	clk.Advance(2 * time.Minute)
	due, err := b.Due(ctx, clk.Now(), 10)
	if err != nil || len(due) != 1 || due[0] != "k" {
		t.Fatalf("due = %v err=%v", due, err)
	}
	again, _ := b.Drain(ctx, "k")
	if len(again) != 1 || again[0].Inbound.ID != "m1" {
		t.Fatalf("again = %+v", again)
	}
	// Drain sem Ack e com mensagem nova une os lotes, na ordem.
	_ = b.Add(ctx, "k", env("m2", clk.Now()), clk.Now())
	both, _ := b.Drain(ctx, "k")
	if len(both) != 2 || both[0].Inbound.ID != "m1" || both[1].Inbound.ID != "m2" {
		t.Fatalf("both = %+v", both)
	}
	_ = b.Ack(ctx, "k")
	clk.Advance(time.Hour)
	if due, _ := b.Due(ctx, clk.Now(), 10); len(due) != 0 {
		t.Fatalf("lote confirmado não volta: %v", due)
	}
}

func TestBufferPendingFirstAtAndErrors(t *testing.T) {
	m, c := newMini(t)
	b, _ := redisstore.NewBuffer(c)
	ctx := context.Background()
	first := gobotlibtest.Epoch()
	_ = b.Add(ctx, "k", env("m1", first), first.Add(5*time.Second))
	_ = b.Add(ctx, "k", env("m2", first.Add(time.Second)), first.Add(2*time.Second))
	p, ok, err := b.Pending(ctx, "k")
	if err != nil || !ok || !p.FirstAt.Equal(first) || p.Count != 2 {
		t.Fatalf("p=%+v ok=%v err=%v", p, ok, err)
	}
	if d, _ := b.Due(ctx, first, 0); d != nil {
		t.Fatal("limit 0")
	}
	m.Lpush("gobot:buf:list:bad", "{")
	if _, _, err := b.Pending(ctx, "bad"); err == nil {
		t.Fatal("envelope inválido no Pending")
	}
	if _, err := b.Drain(ctx, "bad"); err == nil {
		t.Fatal("envelope inválido no Drain")
	}
	m.Close()
	if err := b.Add(ctx, "k", env("m3", first), first); !gobotlib.IsRetryable(err) {
		t.Fatalf("Add: %v", err)
	}
	if _, _, err := b.Pending(ctx, "k"); err == nil {
		t.Fatal("Pending")
	}
	if _, err := b.Due(ctx, first, 1); err == nil {
		t.Fatal("Due")
	}
	if _, err := b.Drain(ctx, "k"); err == nil {
		t.Fatal("Drain")
	}
	if err := b.Ack(ctx, "k"); err == nil {
		t.Fatal("Ack")
	}
	if err := b.Restore(ctx, "k"); err == nil {
		t.Fatal("Restore")
	}
}

func registerWaitAOF(m *miniredis.Miniredis, local int64, calls *atomic.Int32) {
	_ = m.Server().Register("WAITAOF", func(c *server.Peer, _ string, _ []string) {
		calls.Add(1)
		c.WriteLen(2)
		c.WriteInt(int(local))
		c.WriteInt(0)
	})
}

func TestQueueWaitAOF(t *testing.T) {
	ctx := context.Background()
	m, c := newMini(t)
	var calls atomic.Int32
	registerWaitAOF(m, 1, &calls)
	q, err := redisstore.NewQueue(c, "in", redisstore.WithPrefix("p"))
	if err != nil {
		t.Fatal(err)
	}
	payload, _ := env("m1", time.Time{}).Encode()
	if ok, err := q.PublishUnique(ctx, "d", "k", payload); !ok || err != nil {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
	if ok, err := q.PublishUnique(ctx, "d", "k", payload); ok || err != nil {
		t.Fatalf("duplicata: ok=%v err=%v", ok, err)
	}
	if err := q.Publish(ctx, "k", payload); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 {
		t.Fatalf("WAITAOF chamado %d vezes, esperava 3 (inclusive na duplicata)", calls.Load())
	}
	if q.Stream() != "p:stream:in" {
		t.Fatal(q.Stream())
	}

	// Gravação não confirmada no AOF: erro retryable.
	m2, c2 := newMini(t)
	registerWaitAOF(m2, 0, &calls)
	q2, _ := redisstore.NewQueue(c2, "in")
	if _, err := q2.PublishUnique(ctx, "d", "k", payload); !gobotlib.IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
	if err := q2.Publish(ctx, "k", payload); !gobotlib.IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}

	// Servidor sem WAITAOF (ou sem AOF): erro explícito e não retryable.
	_, c3 := newMini(t)
	q3, _ := redisstore.NewQueue(c3, "in")
	if _, err := q3.PublishUnique(ctx, "d", "k", payload); err == nil {
		t.Fatal("sem WAITAOF deveria falhar")
	}
}

func TestQueueRedeliveryPoisonAndMaxLen(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, c := newMini(t)
	q, _ := redisstore.NewQueue(c, "in", append(fast(), redisstore.WithMaxLen(1000), redisstore.WithGroup("g"), redisstore.WithConsumer("c1"), redisstore.WithBatchSize(4), redisstore.WithDedupTTL(time.Hour))...)
	if _, err := m.XAdd(q.Stream(), "*", []string{"p", "k", "d", "não é json"}); err != nil {
		t.Fatal(err)
	}
	payload, _ := env("m1", time.Time{}).Encode()
	if ok, err := q.PublishUnique(ctx, "d", "k", payload); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if err := q.Publish(ctx, "k", payload); err != nil {
		t.Fatal(err)
	}
	var seen atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = q.Consume(ctx, func(_ context.Context, e runtime.Envelope) error {
			if seen.Add(1) == 1 {
				return errors.New("falha")
			}
			return nil
		})
	}()
	deadline := time.After(4 * time.Second)
	for seen.Load() < 3 {
		select {
		case <-deadline:
			t.Fatalf("entregas = %d", seen.Load())
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done
	if n := len(mustStream(t, m, q.Stream()+":poison")); n != 1 {
		t.Fatalf("poison = %d", n)
	}
	if err := q.Consume(context.Background(), nil); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Fatalf("handler nulo: %v", err)
	}
}

func mustStream(t *testing.T, m *miniredis.Miniredis, key string) []miniredis.StreamEntry {
	t.Helper()
	e, err := m.Stream(key)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestQueueRecoversFromMissingGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	m, c := newMini(t)
	q, _ := redisstore.NewQueue(c, "in", fast()...)
	got := make(chan string, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = q.Consume(ctx, func(_ context.Context, e runtime.Envelope) error { got <- e.Inbound.ID; return nil })
	}()
	time.Sleep(100 * time.Millisecond)
	m.Del(q.Stream()) // apaga stream e grupo
	time.Sleep(100 * time.Millisecond)
	payload, _ := env("depois", time.Time{}).Encode()
	_ = q.Publish(ctx, "k", payload)
	select {
	case id := <-got:
		if id != "depois" {
			t.Fatal(id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("o Consume não se recuperou do grupo ausente")
	}
	cancel()
	<-done
}

func TestOptionsValidation(t *testing.T) {
	_, c := newMini(t)
	bad := []redisstore.Option{
		redisstore.WithPrefix(""), redisstore.WithClock(nil), redisstore.WithWaitAOFTimeout(0),
		redisstore.WithDedupTTL(0), redisstore.WithGroup(""), redisstore.WithClaimIdle(0),
		redisstore.WithBlock(0), redisstore.WithBatchSize(0), redisstore.WithMaxLen(-1),
		redisstore.WithRecoverAfter(0), redisstore.WithRetryBackoff(0),
	}
	for i, o := range bad {
		if _, err := redisstore.NewSessionStore(c, o); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("option %d: %v", i, err)
		}
	}
	if _, err := redisstore.NewSessionStore(nil); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Error("cliente nulo")
	}
	if _, err := redisstore.NewLocker(nil); err == nil {
		t.Error("cliente nulo")
	}
	if _, err := redisstore.NewBuffer(nil); err == nil {
		t.Error("cliente nulo")
	}
	if _, err := redisstore.NewQueue(nil, "x"); err == nil {
		t.Error("cliente nulo")
	}
	if _, err := redisstore.NewQueue(c, ""); err == nil {
		t.Error("nome vazio")
	}
	if _, err := redisstore.NewLocker(c, redisstore.WithPrefix("")); err == nil {
		t.Error("prefixo vazio")
	}
	q, _ := redisstore.NewQueue(c, "x")
	if _, err := q.PublishUnique(context.Background(), "", "k", nil); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Errorf("dedup vazia: %v", err)
	}
}

func TestErrorsDoNotLeakKeys(t *testing.T) {
	m, c := newMini(t)
	s, _ := redisstore.NewSessionStore(c)
	m.Close()
	sess := gobotlib.Session{ConversationKey: "whatsapp:123:5511999990000"}
	err := s.Save(context.Background(), &sess, time.Hour)
	if err == nil || contains(err.Error(), "5511999990000") {
		t.Fatalf("o erro não pode conter a chave da conversa: %v", err)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
