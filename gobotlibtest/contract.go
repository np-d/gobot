package gobotlibtest

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/runtime"
)

// ContractOptions ajusta as suítes de contrato a adaptadores que não aceitam o
// relógio fake (ex.: um Redis real, cujo TTL é do servidor).
type ContractOptions struct {
	// SkipTTL pula os subtestes que dependem de avançar o relógio.
	SkipTTL bool
}

func opts(o []ContractOptions) ContractOptions {
	if len(o) > 0 {
		return o[0]
	}
	return ContractOptions{}
}

// RunSessionStoreContract roda o contrato de gobotlib.SessionStore. A fábrica
// recebe o relógio fake e deve devolver um store novo e vazio que o use no TTL.
func RunSessionStoreContract(t *testing.T, newStore func(*FakeClock) gobotlib.SessionStore, o ...ContractOptions) {
	t.Helper()
	ctx := context.Background()
	mk := func() (gobotlib.SessionStore, *FakeClock) { c := NewFakeClock(); return newStore(c), c }
	t.Run("Get de sessão inexistente", func(t *testing.T) {
		s, _ := mk()
		if _, ok, err := s.Get(ctx, "k"); ok || err != nil {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
	})
	t.Run("Save cria com versão 0 e incrementa", func(t *testing.T) {
		s, _ := mk()
		sess := gobotlib.Session{ConversationKey: "k", FlowName: "f"}
		if err := s.Save(ctx, &sess, time.Hour); err != nil || sess.Version != 1 {
			t.Fatalf("err=%v version=%d", err, sess.Version)
		}
		got, ok, err := s.Get(ctx, "k")
		if err != nil || !ok || got.Version != 1 || got.FlowName != "f" {
			t.Fatalf("got=%+v ok=%v err=%v", got, ok, err)
		}
		if err := s.Save(ctx, &got, time.Hour); err != nil || got.Version != 2 {
			t.Fatalf("segundo Save: err=%v version=%d", err, got.Version)
		}
	})
	t.Run("conflito de versão", func(t *testing.T) {
		s, _ := mk()
		a := gobotlib.Session{ConversationKey: "k"}
		if err := s.Save(ctx, &a, time.Hour); err != nil {
			t.Fatal(err)
		}
		stale := a
		if err := s.Save(ctx, &a, time.Hour); err != nil {
			t.Fatal(err)
		}
		err := s.Save(ctx, &stale, time.Hour)
		if !errors.Is(err, gobotlib.ErrVersionConflict) || !gobotlib.IsRetryable(err) {
			t.Fatalf("err = %v", err)
		}
		fresh := gobotlib.Session{ConversationKey: "k"} // versão 0 sobre sessão existente
		if err := s.Save(ctx, &fresh, time.Hour); !errors.Is(err, gobotlib.ErrVersionConflict) {
			t.Fatalf("criar sobre existente: %v", err)
		}
		ghost := gobotlib.Session{ConversationKey: "outra", Version: 3}
		if err := s.Save(ctx, &ghost, time.Hour); !errors.Is(err, gobotlib.ErrVersionConflict) {
			t.Fatalf("versão sem sessão: %v", err)
		}
	})
	t.Run("Get devolve cópia", func(t *testing.T) {
		s, _ := mk()
		sess := gobotlib.Session{ConversationKey: "k", FilledFields: []string{"a"}, Draft: []byte(`{"a":1}`)}
		if err := s.Save(ctx, &sess, time.Hour); err != nil {
			t.Fatal(err)
		}
		got, _, _ := s.Get(ctx, "k")
		got.FilledFields[0] = "mutado"
		got.Draft[2] = 'X'
		again, _, _ := s.Get(ctx, "k")
		if again.FilledFields[0] != "a" || string(again.Draft) != `{"a":1}` {
			t.Fatalf("o armazenado foi alterado: %+v", again)
		}
	})
	t.Run("Delete é idempotente", func(t *testing.T) {
		s, _ := mk()
		sess := gobotlib.Session{ConversationKey: "k"}
		_ = s.Save(ctx, &sess, time.Hour)
		for i := 0; i < 2; i++ {
			if err := s.Delete(ctx, "k"); err != nil {
				t.Fatal(err)
			}
		}
		if _, ok, _ := s.Get(ctx, "k"); ok {
			t.Fatal("sessão deveria ter sido apagada")
		}
	})
	t.Run("conversas independentes", func(t *testing.T) {
		s, _ := mk()
		a, b := gobotlib.Session{ConversationKey: "a"}, gobotlib.Session{ConversationKey: "b"}
		_ = s.Save(ctx, &a, time.Hour)
		_ = s.Save(ctx, &b, time.Hour)
		_ = s.Delete(ctx, "a")
		if _, ok, _ := s.Get(ctx, "b"); !ok {
			t.Fatal("apagar a não pode afetar b")
		}
	})
	t.Run("escritas concorrentes: só uma vence cada versão", func(t *testing.T) {
		s, _ := mk()
		base := gobotlib.Session{ConversationKey: "k"}
		if err := s.Save(ctx, &base, time.Hour); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				c := base
				if err := s.Save(ctx, &c, time.Hour); err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
				} else if !errors.Is(err, gobotlib.ErrVersionConflict) {
					t.Errorf("err inesperado: %v", err)
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("%d escritas venceram a mesma versão", wins)
		}
	})
	if !opts(o).SkipTTL {
		t.Run("TTL expira e Save renova", func(t *testing.T) {
			s, c := mk()
			sess := gobotlib.Session{ConversationKey: "k"}
			_ = s.Save(ctx, &sess, 10*time.Minute)
			c.Advance(9 * time.Minute)
			if err := s.Save(ctx, &sess, 10*time.Minute); err != nil {
				t.Fatal(err)
			}
			c.Advance(9 * time.Minute)
			if _, ok, _ := s.Get(ctx, "k"); !ok {
				t.Fatal("o Save deveria ter renovado o TTL")
			}
			c.Advance(2 * time.Minute)
			if _, ok, _ := s.Get(ctx, "k"); ok {
				t.Fatal("a sessão deveria ter expirado")
			}
			again := gobotlib.Session{ConversationKey: "k"}
			if err := s.Save(ctx, &again, time.Hour); err != nil {
				t.Fatalf("depois de expirar, criar com versão 0 deve funcionar: %v", err)
			}
		})
	}
}

func entry(id string, n int) gobotlib.Entry {
	return gobotlib.Entry{ID: id, ConversationKey: "k", Direction: gobotlib.DirectionIn, Text: fmt.Sprint("t", n), At: Epoch().Add(time.Duration(n) * time.Second)}
}

// RunHistoryStoreContract roda o contrato de gobotlib.HistoryStore.
func RunHistoryStoreContract(t *testing.T, newStore func() gobotlib.HistoryStore) {
	t.Helper()
	ctx := context.Background()
	t.Run("Recent em ordem cronológica e limitado", func(t *testing.T) {
		h := newStore()
		for i := 1; i <= 5; i++ {
			if err := h.Append(ctx, "k", entry(fmt.Sprint("m", i), i)); err != nil {
				t.Fatal(err)
			}
		}
		got, err := h.Recent(ctx, "k", 3)
		if err != nil || len(got) != 3 || got[0].ID != "m3" || got[2].ID != "m5" {
			t.Fatalf("got=%+v err=%v", got, err)
		}
		all, _ := h.Recent(ctx, "k", 100)
		if len(all) != 5 {
			t.Fatalf("len = %d", len(all))
		}
	})
	t.Run("Append idempotente por ID", func(t *testing.T) {
		h := newStore()
		for i := 0; i < 3; i++ {
			_ = h.Append(ctx, "k", entry("m1", 1))
		}
		if got, _ := h.Recent(ctx, "k", 10); len(got) != 1 {
			t.Fatalf("len = %d", len(got))
		}
	})
	t.Run("conversa vazia e conversas independentes", func(t *testing.T) {
		h := newStore()
		if got, err := h.Recent(ctx, "nada", 5); err != nil || len(got) != 0 {
			t.Fatalf("got=%v err=%v", got, err)
		}
		_ = h.Append(ctx, "a", entry("m1", 1))
		if got, _ := h.Recent(ctx, "b", 5); len(got) != 0 {
			t.Fatal("vazamento entre conversas")
		}
	})
}

// RunConversationLogContract roda o contrato de gobotlib.ConversationLog. read
// devolve as entradas gravadas da conversa, em ordem.
func RunConversationLogContract(t *testing.T, newLog func() (gobotlib.ConversationLog, func(conversationKey string) []gobotlib.Entry)) {
	t.Helper()
	ctx := context.Background()
	t.Run("grava em ordem", func(t *testing.T) {
		l, read := newLog()
		for i := 1; i <= 3; i++ {
			if err := l.Append(ctx, entry(fmt.Sprint("m", i), i)); err != nil {
				t.Fatal(err)
			}
		}
		got := read("k")
		if len(got) != 3 || got[0].ID != "m1" || got[2].ID != "m3" {
			t.Fatalf("got = %+v", got)
		}
	})
	t.Run("idempotente por ID", func(t *testing.T) {
		l, read := newLog()
		for i := 0; i < 3; i++ {
			_ = l.Append(ctx, entry("m1", 1))
		}
		if len(read("k")) != 1 {
			t.Fatal("duplicou")
		}
	})
}

// RunSubmissionSinkContract roda o contrato de gobotlib.SubmissionSink. count
// devolve quantas submissões distintas foram gravadas.
func RunSubmissionSinkContract(t *testing.T, newSink func() (gobotlib.SubmissionSink, func() int)) {
	t.Helper()
	ctx := context.Background()
	sub := func(id string) gobotlib.Submission {
		return gobotlib.Submission{SessionID: id, ConversationKey: "k", FlowName: "f", Form: map[string]string{"a": "b"}, SubmittedAt: Epoch()}
	}
	t.Run("grava", func(t *testing.T) {
		s, count := newSink()
		if err := s.Submit(ctx, sub("s1")); err != nil || count() != 1 {
			t.Fatalf("err=%v count=%d", err, count())
		}
	})
	t.Run("mesmo SessionID duas vezes: grava uma e devolve nil", func(t *testing.T) {
		s, count := newSink()
		for i := 0; i < 3; i++ {
			if err := s.Submit(ctx, sub("s1")); err != nil {
				t.Fatalf("tentativa %d: %v", i, err)
			}
		}
		if count() != 1 {
			t.Fatalf("count = %d", count())
		}
	})
	t.Run("SessionIDs diferentes gravam separado", func(t *testing.T) {
		s, count := newSink()
		_ = s.Submit(ctx, sub("s1"))
		_ = s.Submit(ctx, sub("s2"))
		if count() != 2 {
			t.Fatalf("count = %d", count())
		}
	})
}

// RunSenderContract roda o contrato de gobotlib.Sender. O Sender deve estar
// ligado a um canal de teste ou sandbox.
func RunSenderContract(t *testing.T, newSender func() gobotlib.Sender) {
	t.Helper()
	msg := gobotlib.OutboundMessage{ID: "m1:0", ReplyToID: "m1", Channel: "test", To: "u", Body: gobotlib.OutboundText{Body: "olá"}}
	t.Run("Capabilities é estável", func(t *testing.T) {
		s := newSender()
		if s.Capabilities() != s.Capabilities() {
			t.Fatal("Capabilities mudou entre chamadas")
		}
	})
	t.Run("respeita o contexto cancelado", func(t *testing.T) {
		s := newSender()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := s.Send(ctx, msg); err == nil {
			t.Fatal("Send com contexto cancelado deveria falhar")
		}
	})
	t.Run("envia texto", func(t *testing.T) {
		if err := newSender().Send(context.Background(), msg); err != nil {
			t.Fatal(err)
		}
	})
}

// RunQueueContract roda o contrato de runtime.Queue.
func RunQueueContract(t *testing.T, newQueue func() runtime.Queue) {
	t.Helper()
	payload := func(id string) []byte {
		in := gobotlib.InboundMessage{ID: id, Channel: "c", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: id}}
		b, err := runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in}.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	consume := func(t *testing.T, q runtime.Queue, h func(context.Context, runtime.Envelope) error) (stop func()) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = q.Consume(ctx, h) }()
		return func() {
			cancel()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("Consume não retornou depois de cancelar o contexto")
			}
		}
	}
	wait := func(t *testing.T, ch <-chan string, n int) []string {
		t.Helper()
		var got []string
		for len(got) < n {
			select {
			case v := <-ch:
				got = append(got, v)
			case <-time.After(5 * time.Second):
				t.Fatalf("timeout: recebi %v de %d", got, n)
			}
		}
		return got
	}
	t.Run("PublishUnique deduplica", func(t *testing.T) {
		q := newQueue()
		ctx := context.Background()
		if ok, err := q.PublishUnique(ctx, "d1", "k", payload("m1")); !ok || err != nil {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if ok, err := q.PublishUnique(ctx, "d1", "k", payload("m1")); ok || err != nil {
			t.Fatalf("duplicata: ok=%v err=%v", ok, err)
		}
		if ok, _ := q.PublishUnique(ctx, "d2", "k", payload("m2")); !ok {
			t.Fatal("outra chave deve entrar")
		}
	})
	t.Run("Consume entrega e preenche o ID", func(t *testing.T) {
		q := newQueue()
		ctx := context.Background()
		_ = q.Publish(ctx, "k", payload("m1"))
		_ = q.Publish(ctx, "k", payload("m2"))
		got := make(chan string, 8)
		stop := consume(t, q, func(_ context.Context, e runtime.Envelope) error {
			if e.ID == "" || e.Inbound == nil {
				t.Errorf("envelope incompleto: %+v", e)
			}
			got <- e.Inbound.ID
			return nil
		})
		defer stop()
		ids := wait(t, got, 2)
		if !(ids[0] == "m1" && ids[1] == "m2" || ids[0] == "m2" && ids[1] == "m1") {
			t.Fatalf("ids = %v", ids)
		}
	})
	t.Run("erro do handler reentrega (sem ack)", func(t *testing.T) {
		q := newQueue()
		_ = q.Publish(context.Background(), "k", payload("m1"))
		got := make(chan string, 8)
		var mu sync.Mutex
		n := 0
		stop := consume(t, q, func(_ context.Context, e runtime.Envelope) error {
			mu.Lock()
			n++
			cur := n
			mu.Unlock()
			got <- e.Inbound.ID
			if cur == 1 {
				return errors.New("falha")
			}
			return nil
		})
		defer stop()
		if ids := wait(t, got, 2); ids[0] != "m1" || ids[1] != "m1" {
			t.Fatalf("ids = %v", ids)
		}
	})
	t.Run("Consume retorna ao cancelar o contexto", func(t *testing.T) {
		q := newQueue()
		stop := consume(t, q, func(context.Context, runtime.Envelope) error { return nil })
		stop()
	})
	t.Run("mensagem publicada depois do Consume é entregue", func(t *testing.T) {
		q := newQueue()
		got := make(chan string, 2)
		stop := consume(t, q, func(_ context.Context, e runtime.Envelope) error { got <- e.Inbound.ID; return nil })
		defer stop()
		_ = q.Publish(context.Background(), "k", payload("tarde"))
		wait(t, got, 1)
	})
}

// RunLockerContract roda o contrato de runtime.Locker. A fábrica recebe o
// relógio fake (use SkipTTL se o adaptador tem relógio próprio).
func RunLockerContract(t *testing.T, newLocker func(*FakeClock) runtime.Locker, o ...ContractOptions) {
	t.Helper()
	ctx := context.Background()
	mk := func() (runtime.Locker, *FakeClock) { c := NewFakeClock(); return newLocker(c), c }
	t.Run("exclusão mútua e liberação", func(t *testing.T) {
		l, _ := mk()
		unlock, ok, err := l.TryLock(ctx, "k", time.Minute)
		if !ok || err != nil {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
		if _, ok, _ := l.TryLock(ctx, "k", time.Minute); ok {
			t.Fatal("a chave está travada")
		}
		if _, ok, _ := l.TryLock(ctx, "outra", time.Minute); !ok {
			t.Fatal("chaves independentes")
		}
		if err := unlock(ctx); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := l.TryLock(ctx, "k", time.Minute); !ok {
			t.Fatal("depois do unlock a chave volta a ficar livre")
		}
	})
	t.Run("unlock repetido é inofensivo", func(t *testing.T) {
		l, _ := mk()
		unlock, _, _ := l.TryLock(ctx, "k", time.Minute)
		_ = unlock(ctx)
		_ = unlock(ctx)
	})
	t.Run("só um dos concorrentes obtém o lock", func(t *testing.T) {
		l, _ := mk()
		var wg sync.WaitGroup
		var mu sync.Mutex
		got := 0
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, ok, _ := l.TryLock(ctx, "k", time.Minute); ok {
					mu.Lock()
					got++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if got != 1 {
			t.Fatalf("%d obtiveram o lock", got)
		}
	})
	if !opts(o).SkipTTL {
		t.Run("o lock expira pelo TTL e o unlock antigo não libera o novo dono", func(t *testing.T) {
			l, c := mk()
			oldUnlock, _, _ := l.TryLock(ctx, "k", time.Minute)
			c.Advance(2 * time.Minute)
			newUnlock, ok, _ := l.TryLock(ctx, "k", time.Minute)
			if !ok {
				t.Fatal("depois do TTL o lock deve poder ser tomado")
			}
			_ = oldUnlock(ctx)
			if _, ok, _ := l.TryLock(ctx, "k", time.Minute); ok {
				t.Fatal("o unlock do dono antigo não pode liberar o lock do novo dono")
			}
			_ = newUnlock(ctx)
		})
	}
}

// RunBufferContract roda o contrato de runtime.Buffer.
func RunBufferContract(t *testing.T, newBuffer func() runtime.Buffer) {
	t.Helper()
	ctx := context.Background()
	env := func(id string) runtime.Envelope {
		in := gobotlib.InboundMessage{ID: id, Channel: "c", AccountID: "a", From: gobotlib.Participant{ID: "u"}, Content: gobotlib.Text{Body: id}}
		return runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in, ReceivedAt: Epoch()}
	}
	ids := func(es []runtime.Envelope) []string {
		var out []string
		for _, e := range es {
			out = append(out, e.Inbound.ID)
		}
		return out
	}
	eq := func(a, b []string) bool { return fmt.Sprint(a) == fmt.Sprint(b) }
	t.Run("Add mantém a ordem e só estende o vencimento", func(t *testing.T) {
		b := newBuffer()
		_ = b.Add(ctx, "k", env("m1"), Epoch().Add(5*time.Second))
		_ = b.Add(ctx, "k", env("m2"), Epoch().Add(3*time.Second)) // não antecipa
		p, ok, err := b.Pending(ctx, "k")
		if err != nil || !ok || p.Count != 2 || !p.DueAt.Equal(Epoch().Add(5*time.Second)) {
			t.Fatalf("pending=%+v ok=%v err=%v", p, ok, err)
		}
		_ = b.Add(ctx, "k", env("m3"), Epoch().Add(8*time.Second)) // estende
		p, _, _ = b.Pending(ctx, "k")
		if !p.DueAt.Equal(Epoch().Add(8 * time.Second)) {
			t.Fatalf("DueAt = %v", p.DueAt)
		}
		got, _ := b.Drain(ctx, "k")
		if !eq(ids(got), []string{"m1", "m2", "m3"}) {
			t.Fatalf("ordem = %v", ids(got))
		}
	})
	t.Run("Pending sem lote", func(t *testing.T) {
		if _, ok, err := newBuffer().Pending(ctx, "k"); ok || err != nil {
			t.Fatalf("ok=%v err=%v", ok, err)
		}
	})
	t.Run("Due respeita o vencimento, o limite e a ordem", func(t *testing.T) {
		b := newBuffer()
		_ = b.Add(ctx, "tarde", env("a"), Epoch().Add(10*time.Second))
		_ = b.Add(ctx, "cedo", env("b"), Epoch().Add(2*time.Second))
		_ = b.Add(ctx, "meio", env("c"), Epoch().Add(5*time.Second))
		if got, _ := b.Due(ctx, Epoch().Add(time.Second), 10); len(got) != 0 {
			t.Fatalf("nada venceu: %v", got)
		}
		if got, _ := b.Due(ctx, Epoch().Add(6*time.Second), 10); !eq(got, []string{"cedo", "meio"}) {
			t.Fatalf("due = %v", got)
		}
		if got, _ := b.Due(ctx, Epoch().Add(time.Minute), 2); !eq(got, []string{"cedo", "meio"}) {
			t.Fatalf("limite: %v", got)
		}
	})
	t.Run("Drain tira a conversa de Due; Ack descarta", func(t *testing.T) {
		b := newBuffer()
		_ = b.Add(ctx, "k", env("m1"), Epoch())
		got, _ := b.Drain(ctx, "k")
		if len(got) != 1 {
			t.Fatalf("got = %v", ids(got))
		}
		if due, _ := b.Due(ctx, Epoch().Add(time.Hour), 10); len(due) != 0 {
			t.Fatalf("due = %v", due)
		}
		if _, ok, _ := b.Pending(ctx, "k"); ok {
			t.Fatal("o lote drenado não está mais pendente")
		}
		if err := b.Ack(ctx, "k"); err != nil {
			t.Fatal(err)
		}
		_ = b.Restore(ctx, "k") // nada a restaurar depois do Ack
		if due, _ := b.Due(ctx, Epoch().Add(time.Hour), 10); len(due) != 0 {
			t.Fatal("o lote confirmado não volta")
		}
	})
	t.Run("Restore devolve o lote à frente das mensagens novas, já vencido", func(t *testing.T) {
		b := newBuffer()
		_ = b.Add(ctx, "k", env("m1"), Epoch().Add(5*time.Second))
		_, _ = b.Drain(ctx, "k")
		_ = b.Add(ctx, "k", env("m2"), Epoch().Add(30*time.Second)) // chegou durante o processamento
		if err := b.Restore(ctx, "k"); err != nil {
			t.Fatal(err)
		}
		got, _ := b.Drain(ctx, "k")
		if !eq(ids(got), []string{"m1", "m2"}) {
			t.Fatalf("ordem = %v", ids(got))
		}
	})
	t.Run("Restore deixa o lote vencido", func(t *testing.T) {
		b := newBuffer()
		_ = b.Add(ctx, "k", env("m1"), Epoch().Add(time.Hour))
		_, _ = b.Drain(ctx, "k")
		_ = b.Restore(ctx, "k")
		if due, _ := b.Due(ctx, Epoch(), 10); !eq(due, []string{"k"}) {
			t.Fatalf("due = %v", due)
		}
	})
	t.Run("Drain sem lote devolve vazio", func(t *testing.T) {
		if got, err := newBuffer().Drain(ctx, "k"); err != nil || len(got) != 0 {
			t.Fatalf("got=%v err=%v", got, err)
		}
	})
}
