package runtime_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/runtime"
)

func outbound(id, text string) runtime.Envelope {
	return runtime.Envelope{Kind: runtime.KindOutbound, Outbound: &gobotlib.OutboundMessage{ID: id, Channel: "test", To: "u", Body: gobotlib.OutboundText{Body: text}}}
}

func newDeliverer(t *testing.T, k *gobotlibtest.Kit, s gobotlib.Sender, opts ...runtime.DelivererOption) (*runtime.Deliverer, *gobotlibtest.Queue) {
	t.Helper()
	dlq := gobotlibtest.NewQueue()
	d, err := runtime.NewDeliverer(k.Out, map[gobotlib.ChannelID]gobotlib.Sender{"test": s},
		append([]runtime.DelivererOption{runtime.WithDelivererClock(k.Clock), runtime.WithDeadLetter(dlq)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return d, dlq
}

type retryable struct{ error }

func (retryable) Retryable() bool { return true }

func TestDeliverSendsAndDeduplicates(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{Buttons: true})
	d, _ := newDeliverer(t, k, s, runtime.WithDedupSize(2))
	ctx := context.Background()
	for i := 0; i < 2; i++ { // reentrega da fila
		if err := d.Deliver(ctx, outbound("a:0", "oi")); err != nil {
			t.Fatal(err)
		}
	}
	if len(s.Sent()) != 1 {
		t.Fatalf("o mesmo ID não é enviado duas vezes: %d", len(s.Sent()))
	}
	_ = d.Deliver(ctx, outbound("b:0", "x"))
	_ = d.Deliver(ctx, outbound("c:0", "x")) // empurra a:0 para fora da memória de 2
	_ = d.Deliver(ctx, outbound("a:0", "oi"))
	if len(s.Sent()) != 4 {
		t.Fatalf("a memória de deduplicação é limitada: %d", len(s.Sent()))
	}
}

func TestDeliverRetryableThenSuccess(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{})
	s.FailNext(2, retryable{errors.New("429")})
	d, dlq := newDeliverer(t, k, s, runtime.WithMaxAttempts(3), runtime.WithBackoff(time.Second, 10*time.Second))
	done := make(chan error, 1)
	go func() { done <- d.Deliver(context.Background(), outbound("a:0", "oi")) }()
	k.Clock.BlockUntil(1)
	k.Clock.Advance(time.Second) // 1º backoff
	k.Clock.BlockUntil(1)
	k.Clock.Advance(2 * time.Second) // 2º backoff, dobrado
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if len(s.Sent()) != 1 || dlq.Len() != 0 {
		t.Fatalf("enviadas=%d dlq=%d", len(s.Sent()), dlq.Len())
	}
}

func TestDeliverRetryableExhaustedGoesToDeadLetter(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{})
	s.FailNext(10, retryable{errors.New("503")})
	d, dlq := newDeliverer(t, k, s, runtime.WithMaxAttempts(2), runtime.WithBackoff(time.Second, time.Second))
	done := make(chan error, 1)
	go func() { done <- d.Deliver(context.Background(), outbound("a:0", "oi")) }()
	k.Clock.BlockUntil(1)
	k.Clock.Advance(time.Second)
	if err := <-done; err != nil {
		t.Fatalf("a dead letter confirma a mensagem: %v", err)
	}
	got := dlq.PopAll()
	if len(got) != 1 || got[0].Error == "" || got[0].Outbound.ID != "a:0" {
		t.Fatalf("dlq = %+v", got)
	}
}

func TestDeliverNonRetryableFailsImmediately(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{})
	s.FailNext(10, errors.New("400: número inválido"))
	d, dlq := newDeliverer(t, k, s, runtime.WithMaxAttempts(5))
	if err := d.Deliver(context.Background(), outbound("a:0", "oi")); err != nil {
		t.Fatal(err)
	}
	if k.Clock.Waiters() != 0 || dlq.Len() != 1 {
		t.Fatalf("sem retry: waiters=%d dlq=%d", k.Clock.Waiters(), dlq.Len())
	}
}

func TestDeliverWithoutDeadLetterDropsAndLogs(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{})
	s.FailNext(1, errors.New("x"))
	d, err := runtime.NewDeliverer(k.Out, map[gobotlib.ChannelID]gobotlib.Sender{"test": s}, runtime.WithDelivererLogger(nil))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Deliver(context.Background(), outbound("a:0", "oi")); err != nil {
		t.Fatal(err)
	}
}

func TestDeliverUnknownChannelAndInvalidEnvelope(t *testing.T) {
	k := gobotlibtest.NewKit()
	d, dlq := newDeliverer(t, k, gobotlibtest.NewSender(gobotlib.Capabilities{}))
	env := outbound("a:0", "oi")
	env.Outbound.Channel = "outro"
	if err := d.Deliver(context.Background(), env); err != nil || dlq.Len() != 1 {
		t.Fatalf("err=%v dlq=%d", err, dlq.Len())
	}
	if err := d.Deliver(context.Background(), runtime.Envelope{Kind: runtime.KindInbound}); err != nil {
		t.Fatalf("envelope inválido é descartado sem erro: %v", err)
	}
}

func TestDeliverContextCanceledIsRedelivered(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{})
	d, dlq := newDeliverer(t, k, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := d.Deliver(ctx, outbound("a:0", "oi")); err == nil || dlq.Len() != 0 {
		t.Fatalf("encerrando: devolve erro para reentregar (err=%v dlq=%d)", err, dlq.Len())
	}
	// Cancelado durante o backoff.
	s.FailNext(1, retryable{errors.New("429")})
	ctx2, cancel2 := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Deliver(ctx2, outbound("b:0", "oi")) }()
	k.Clock.BlockUntil(1)
	cancel2()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeliverDegradesToChannelCapabilities(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{Buttons: false, MaxTextLen: 20})
	d, _ := newDeliverer(t, k, s)
	env := runtime.Envelope{Kind: runtime.KindOutbound, Outbound: &gobotlib.OutboundMessage{ID: "a:0", Channel: "test", To: "u", Body: gobotlib.OutboundButtons{Body: "Confirma?", Buttons: []gobotlib.Button{{ID: "c", Title: "Confirmar"}, {ID: "x", Title: "Cancelar"}}}}}
	if err := d.Deliver(context.Background(), env); err != nil {
		t.Fatal(err)
	}
	txt, ok := s.Sent()[0].Body.(gobotlib.OutboundText)
	if !ok || txt.Body != "Confirma?\n1. Confirm" {
		t.Fatalf("body = %+v", s.Sent()[0].Body)
	}
}

func TestDelivererRunConsumesQueue(t *testing.T) {
	k := gobotlibtest.NewKit()
	s := gobotlibtest.NewSender(gobotlib.Capabilities{})
	d, _ := newDeliverer(t, k, s)
	b, _ := outbound("a:0", "oi").Encode()
	_ = k.Out.Publish(context.Background(), "u", b)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	s.WaitSent(1)
	cancel()
	if err := <-done; err != nil || len(s.Sent()) != 1 {
		t.Fatalf("err=%v sent=%d", err, len(s.Sent()))
	}
}

func TestNewDelivererValidation(t *testing.T) {
	k := gobotlibtest.NewKit()
	sender := gobotlibtest.NewSender(gobotlib.Capabilities{})
	ok := map[gobotlib.ChannelID]gobotlib.Sender{"test": sender}
	for name, fn := range map[string]func() error{
		"sem fila":    func() error { _, err := runtime.NewDeliverer(nil, ok); return err },
		"sem senders": func() error { _, err := runtime.NewDeliverer(k.Out, nil); return err },
		"sender nulo": func() error {
			_, err := runtime.NewDeliverer(k.Out, map[gobotlib.ChannelID]gobotlib.Sender{"test": nil})
			return err
		},
		"tentativas": func() error { _, err := runtime.NewDeliverer(k.Out, ok, runtime.WithMaxAttempts(0)); return err },
		"backoff": func() error {
			_, err := runtime.NewDeliverer(k.Out, ok, runtime.WithBackoff(time.Minute, time.Second))
			return err
		},
		"dedup": func() error { _, err := runtime.NewDeliverer(k.Out, ok, runtime.WithDedupSize(0)); return err },
	} {
		if err := fn(); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
