package gobotlibtest

import (
	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/message"
)

// Kit reúne todos os fakes, ligados ao mesmo relógio, para montar um Bot de teste:
//
//	kit := gobotlibtest.NewKit()
//	kit.Catalog.Set("ask.nome", "Qual o seu nome?")
//	bot, err := gobotlib.New(kit.Sessions, append(kit.Options(), gobotlib.WithFlows(f))...)
//	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(kit), gobotlibtest.WithFlows(f))
type Kit struct {
	Clock     *FakeClock
	Sessions  *SessionStore
	History   *HistoryStore
	Log       *ConversationLog
	Sink      *SubmissionSink
	Sender    *Sender
	Knowledge *Knowledge
	Decisions *DecisionModel
	LLM       *LLM
	Catalog   *message.Catalog
	Decider   *decision.Decider
	In, Out   *Queue
	Locker    *Locker
	Buffer    *Buffer
}

// NewKit cria os fakes. O Decider usa o fake de decisões, sem timeout.
func NewKit() *Kit {
	clock := NewFakeClock()
	k := &Kit{
		Clock: clock, Sessions: NewSessionStore(clock), History: NewHistoryStore(), Log: NewConversationLog(),
		Sink: NewSubmissionSink(), Sender: NewSender(gobotlib.Capabilities{Buttons: true, Lists: true}),
		Knowledge: NewKnowledge(), Decisions: NewDecisionModel(), LLM: NewLLM(), Catalog: message.NewCatalog(),
		In: NewQueue(), Out: NewQueue(), Locker: NewLocker(clock), Buffer: NewBuffer(),
	}
	k.Decider, _ = decision.NewDecider(k.Decisions, decision.WithClock(clock))
	return k
}

// Options devolve as options que ligam os fakes ao Bot (relógio, histórico,
// registro, sink, catálogo, decider e LLM). O SessionStore é o primeiro
// argumento de gobotlib.New. O Knowledge só é ligado com WithKnowledge.
func (k *Kit) Options() []gobotlib.Option {
	return []gobotlib.Option{
		gobotlib.WithClock(k.Clock), gobotlib.WithHistory(k.History), gobotlib.WithConversationLog(k.Log),
		gobotlib.WithSubmissionSink(k.Sink), gobotlib.WithCatalog(k.Catalog), gobotlib.WithDecider(k.Decider), gobotlib.WithLLM(k.LLM),
	}
}
