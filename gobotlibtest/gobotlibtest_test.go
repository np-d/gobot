package gobotlibtest_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/runtime"
)

func TestFakesPassTheirContracts(t *testing.T) {
	t.Run("SessionStore", func(t *testing.T) {
		gobotlibtest.RunSessionStoreContract(t, func(c *gobotlibtest.FakeClock) gobotlib.SessionStore { return gobotlibtest.NewSessionStore(c) })
	})
	t.Run("HistoryStore", func(t *testing.T) {
		gobotlibtest.RunHistoryStoreContract(t, func() gobotlib.HistoryStore { return gobotlibtest.NewHistoryStore() })
	})
	t.Run("ConversationLog", func(t *testing.T) {
		gobotlibtest.RunConversationLogContract(t, func() (gobotlib.ConversationLog, func(string) []gobotlib.Entry) {
			l := gobotlibtest.NewConversationLog()
			return l, l.Entries
		})
	})
	t.Run("SubmissionSink", func(t *testing.T) {
		gobotlibtest.RunSubmissionSinkContract(t, func() (gobotlib.SubmissionSink, func() int) {
			s := gobotlibtest.NewSubmissionSink()
			return s, func() int { return len(s.Submissions()) }
		})
	})
	t.Run("Sender", func(t *testing.T) {
		gobotlibtest.RunSenderContract(t, func() gobotlib.Sender { return gobotlibtest.NewSender(gobotlib.Capabilities{Buttons: true}) })
	})
	t.Run("Queue", func(t *testing.T) {
		gobotlibtest.RunQueueContract(t, func() runtime.Queue { return gobotlibtest.NewQueue() })
	})
	t.Run("Locker", func(t *testing.T) {
		gobotlibtest.RunLockerContract(t, func(c *gobotlibtest.FakeClock) runtime.Locker { return gobotlibtest.NewLocker(c) })
	})
	t.Run("Buffer", func(t *testing.T) {
		gobotlibtest.RunBufferContract(t, func() runtime.Buffer { return gobotlibtest.NewBuffer() })
	})
	t.Run("DecisionModel", func(t *testing.T) {
		gobotlibtest.RunDecisionModelContract(t, func() decision.DecisionModel {
			m := gobotlibtest.NewDecisionModel()
			m.On("q1").Yes(0.9)
			m.On("q2").Choose("a", 0.9)
			return m
		})
	})
}

func TestFakeClock(t *testing.T) {
	c := gobotlibtest.NewFakeClock()
	start := c.Now()
	ch := c.After(time.Minute)
	if c.Waiters() != 1 {
		t.Fatal("um timer pendente")
	}
	select {
	case <-ch:
		t.Fatal("não deveria disparar antes")
	default:
	}
	c.Advance(30 * time.Second)
	c.Set(start) // nunca volta no tempo
	if !c.Now().Equal(start.Add(30 * time.Second)) {
		t.Fatalf("now = %v", c.Now())
	}
	c.Advance(31 * time.Second)
	select {
	case <-ch:
	default:
		t.Fatal("deveria ter disparado")
	}
	if got := <-c.After(0); got.IsZero() {
		t.Fatal("After(0) dispara na hora")
	}
	// BlockUntil sincroniza com uma goroutine que chama After.
	done := make(chan struct{})
	go func() { <-c.After(time.Second); close(done) }()
	c.BlockUntil(1)
	c.Advance(time.Second)
	<-done
}

func TestFailureInjection(t *testing.T) {
	ctx := context.Background()
	c := gobotlibtest.NewFakeClock()
	boom := errors.New("boom")
	ss := gobotlibtest.NewSessionStore(c)
	ss.FailNext(1, boom)
	if _, _, err := ss.Get(ctx, "k"); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := ss.Get(ctx, "k"); err != nil {
		t.Fatalf("a falha vale só uma vez: %v", err)
	}
	hs := gobotlibtest.NewHistoryStore()
	hs.FailNext(2, nil)
	if err := hs.Append(ctx, "k", gobotlib.Entry{ID: "1"}); !errors.Is(err, gobotlibtest.ErrInjected) {
		t.Fatalf("err = %v", err)
	}
	if _, err := hs.Recent(ctx, "k", 1); !errors.Is(err, gobotlibtest.ErrInjected) {
		t.Fatalf("err = %v", err)
	}
	q := gobotlibtest.NewQueue()
	q.FailNext(1, nil)
	if _, err := q.PublishUnique(ctx, "d", "k", []byte(`{}`)); err == nil {
		t.Fatal("PublishUnique deveria falhar")
	}
	valid, _ := runtime.Envelope{Kind: runtime.KindOutbound, Outbound: &gobotlib.OutboundMessage{ID: "1"}}.Encode()
	if err := q.Publish(ctx, "k", valid); err != nil {
		t.Fatal(err)
	}
	if q.Len() != 1 || len(q.PopAll()) != 1 || q.Len() != 0 {
		t.Fatal("Len/PopAll")
	}
	l := gobotlibtest.NewLocker(c)
	l.FailNext(1, nil)
	if _, _, err := l.TryLock(ctx, "k", time.Second); err == nil {
		t.Fatal("TryLock deveria falhar")
	}
	if _, ok, _ := l.TryLock(ctx, "k", time.Second); !ok || !l.Held("k") {
		t.Fatal("Held")
	}
	b := gobotlibtest.NewBuffer()
	b.FailNext(1, nil)
	if err := b.Add(ctx, "k", runtime.Envelope{}, c.Now()); err == nil {
		t.Fatal("Add deveria falhar")
	}
	sk := gobotlibtest.NewSubmissionSink()
	sk.FailNext(1, nil)
	if err := sk.Submit(ctx, gobotlib.Submission{SessionID: "s"}); err == nil {
		t.Fatal("Submit deveria falhar")
	}
	lg := gobotlibtest.NewConversationLog()
	lg.FailNext(1, nil)
	if err := lg.Append(ctx, gobotlib.Entry{ID: "1"}); err == nil {
		t.Fatal("Append deveria falhar")
	}
	sd := gobotlibtest.NewSender(gobotlib.Capabilities{})
	sd.FailNext(1, nil)
	if err := sd.Send(ctx, gobotlib.OutboundMessage{}); err == nil {
		t.Fatal("Send deveria falhar")
	}
	_ = sd.Send(ctx, gobotlib.OutboundMessage{ID: "x"})
	if len(sd.Sent()) != 1 {
		t.Fatal("Sent")
	}
	kn := gobotlibtest.NewKnowledge(gobotlib.Snippet{Text: "a"}, gobotlib.Snippet{Text: "b"})
	if got, _ := kn.Search(ctx, "q", 1); len(got) != 1 {
		t.Fatal("limit")
	}
	kn.FailNext(1, nil)
	if _, err := kn.Search(ctx, "q", 0); err == nil {
		t.Fatal("Search deveria falhar")
	}
}

func TestScriptedModels(t *testing.T) {
	ctx := context.Background()
	m := gobotlibtest.NewDecisionModel()
	ask := func(key string, q decision.Question) decision.Answer {
		resp, err := m.Decide(ctx, decision.Request{Questions: map[string]decision.Question{key: q}})
		if err != nil {
			t.Fatal(err)
		}
		return resp.Answers[key]
	}
	opts := []decision.Option{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	m.On("c").Choose("a", 0.8)
	if a := ask("c", decision.Question{Kind: decision.KindChoice, Options: opts}); a.Choice != "a" || a.Probabilities["b"] < 0.09 {
		t.Fatalf("choose = %+v", a)
	}
	m.On("c").ChooseWithConfidence("b", 0.9, 0.5)
	if a := ask("c", decision.Question{Kind: decision.KindChoice, Options: opts}); a.Choice != "b" || a.Confidence == nil || *a.Confidence != 0.5 {
		t.Fatalf("confidence = %+v", a)
	}
	m.On("n").No(0.9)
	if a := ask("n", decision.Question{Kind: decision.KindNoul}); a.P > 0.11 {
		t.Fatalf("no = %+v", a)
	}
	m.On("e").ExtractWithSpan("v", "sp", 0.9)
	if a := ask("e", decision.Question{Kind: decision.KindExtract}); a.Value == nil || a.Span == nil || a.Span.Text != "sp" {
		t.Fatalf("span = %+v", a)
	}
	m.On("e").ExtractNone()
	if a := ask("e", decision.Question{Kind: decision.KindExtract}); a.Value != nil {
		t.Fatalf("none = %+v", a)
	}
	m.On("s").Score(1, 0.7)
	if a := ask("s", decision.Question{Kind: decision.KindScore, Levels: []string{"x", "y"}}); a.Probabilities["y"] != 0.7 {
		t.Fatalf("score = %+v", a)
	}
	m.On("f").Func(func(decision.Request, decision.Question) decision.Answer {
		return decision.Answer{Kind: decision.KindNoul, P: 1}
	})
	if a := ask("f", decision.Question{Kind: decision.KindNoul}); a.P != 1 {
		t.Fatalf("func = %+v", a)
	}
	if a := ask("sem-regra", decision.Question{Kind: decision.KindNoul}); !a.Refused {
		t.Fatal("pergunta sem regra é recusada (falha fechada)")
	}
	m.On("f").Clear()
	if !ask("f", decision.Question{Kind: decision.KindNoul}).Refused {
		t.Fatal("regra limpa")
	}
	if len(m.Calls()) == 0 || !m.Asked("f") {
		t.Fatal("chamadas registradas")
	}
	m.Reset()
	if len(m.Calls()) != 0 {
		t.Fatal("Reset")
	}
	m.BlockUntilCanceled(true)
	cctx, cancel := context.WithTimeout(ctx, 10*time.Millisecond)
	defer cancel()
	if _, err := m.Decide(cctx, decision.Request{}); err == nil {
		t.Fatal("deveria bloquear até o timeout")
	}

	l := gobotlibtest.NewLLM()
	if _, err := l.Next(ctx, requestZero()); !errors.Is(err, gobotlibtest.ErrScriptExhausted) {
		t.Fatalf("err = %v", err)
	}
	l.ThenText("a").ThenError(nil)
	if turn, _ := l.Next(ctx, requestZero()); turn.Text != "a" {
		t.Fatal("texto")
	}
	if _, err := l.Next(ctx, requestZero()); !errors.Is(err, gobotlibtest.ErrInjected) {
		t.Fatal("erro")
	}
	l.Reset()
	if len(l.Calls()) != 0 || l.Remaining() != 0 {
		t.Fatal("Reset")
	}
}

func TestCadastroHelpers(t *testing.T) {
	h, k, bot := gobotlibtest.NewCadastroHarness(t, nil)
	if bot == nil || h.Kit() != k || h.Decisions() != k.Decisions || h.LLM() != k.LLM {
		t.Fatal("acessores do harness")
	}
	h.User("oi").ExpectReplies(1).ExpectMessage("ask.nome").ExpectNoError()
	if tr := h.TryUser("Maria"); tr.Err != nil || len(tr.Texts()) != 1 {
		t.Fatalf("tr = %+v", tr)
	}
}

func requestZero() llm.ModelRequest { return llm.ModelRequest{} }

func TestEngineContractAgainstProgrammed(t *testing.T) {
	gobotlibtest.RunEngineContract(t, func() engine.Engine { return programmed.New() })
}

func TestHarnessAssertions(t *testing.T) {
	h, k, _ := gobotlibtest.NewCadastroHarness(t, nil)
	h.User("oi").ExpectText("nome").ExpectEvent(gobotlib.EventFlowStarted).ExpectState(gobotlib.StateCollecting).ExpectFilled("nome", false)
	h.User("Maria").ExpectDraft("nome", "Maria")
	h.User("m@ex.com")
	h.User("Campinas").ExpectButton(engine.PayloadConfirm).ExpectSubmissions(0)
	h.Confirm().ExpectSubmissions(1).ExpectState(gobotlib.StateCompleted)
	if k.Sender == nil || h.ConversationKey() == "" {
		t.Fatal("kit/conversa")
	}
	h.Click(engine.PayloadConfirm).ExpectNoError()
	h.User("de novo")
	h.Advance(time.Second).ExpectNoReply()
}
