package gobotlibtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/np-d/gobotlib"
)

// ErrInjected é o erro padrão dos fakes quando se pede uma falha sem erro específico.
var ErrInjected = errors.New("gobotlibtest: falha injetada")

// failer guarda falhas injetadas: as próximas n chamadas devolvem err.
type failer struct {
	mu  sync.Mutex
	n   int
	err error
}

func (f *failer) fail(n int, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		err = ErrInjected
	}
	f.n, f.err = n, err
}

func (f *failer) take() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n > 0 {
		f.n--
		return f.err
	}
	return nil
}

// SessionStore é o fake em memória de gobotlib.SessionStore, com TTL pelo relógio.
type SessionStore struct {
	failer
	mu    sync.Mutex
	clock gobotlib.Clock
	items map[string]sessionItem
}

type sessionItem struct {
	s       gobotlib.Session
	expires time.Time
}

// NewSessionStore cria o store; o relógio decide a expiração do TTL.
func NewSessionStore(clock gobotlib.Clock) *SessionStore {
	return &SessionStore{clock: clock, items: map[string]sessionItem{}}
}

// FailNext faz as próximas n chamadas (Get ou Save) devolverem err.
func (s *SessionStore) FailNext(n int, err error) { s.fail(n, err) }

// Get implementa gobotlib.SessionStore.
func (s *SessionStore) Get(_ context.Context, key string) (gobotlib.Session, bool, error) {
	if err := s.take(); err != nil {
		return gobotlib.Session{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	it, ok := s.items[key]
	if !ok || !s.clock.Now().Before(it.expires) {
		delete(s.items, key)
		return gobotlib.Session{}, false, nil
	}
	return it.s.Clone(), true, nil
}

// Save implementa gobotlib.SessionStore com concorrência otimista.
func (s *SessionStore) Save(_ context.Context, sess *gobotlib.Session, ttl time.Duration) error {
	if err := s.take(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.items[sess.ConversationKey]
	if ok && !s.clock.Now().Before(cur.expires) {
		delete(s.items, sess.ConversationKey)
		ok = false
	}
	switch {
	case ok && cur.s.Version != sess.Version:
		return fmt.Errorf("%w: armazenada %d, recebida %d", gobotlib.ErrVersionConflict, cur.s.Version, sess.Version)
	case !ok && sess.Version != 0:
		return fmt.Errorf("%w: sessão inexistente com versão %d", gobotlib.ErrVersionConflict, sess.Version)
	}
	sess.Version++
	s.items[sess.ConversationKey] = sessionItem{s: sess.Clone(), expires: s.clock.Now().Add(ttl)}
	return nil
}

// Delete implementa gobotlib.SessionStore.
func (s *SessionStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, key)
	return nil
}

// HistoryStore é o fake em memória de gobotlib.HistoryStore.
type HistoryStore struct {
	failer
	mu    sync.Mutex
	items map[string][]gobotlib.Entry
}

// NewHistoryStore cria o store.
func NewHistoryStore() *HistoryStore { return &HistoryStore{items: map[string][]gobotlib.Entry{}} }

// FailNext faz as próximas n chamadas devolverem err.
func (h *HistoryStore) FailNext(n int, err error) { h.fail(n, err) }

// Append implementa gobotlib.HistoryStore, idempotente por Entry.ID.
func (h *HistoryStore) Append(_ context.Context, key string, e gobotlib.Entry) error {
	if err := h.take(); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if slices.ContainsFunc(h.items[key], func(x gobotlib.Entry) bool { return x.ID == e.ID }) {
		return nil
	}
	h.items[key] = append(h.items[key], e)
	return nil
}

// Recent implementa gobotlib.HistoryStore.
func (h *HistoryStore) Recent(_ context.Context, key string, n int) ([]gobotlib.Entry, error) {
	if err := h.take(); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	all := h.items[key]
	if n < len(all) {
		all = all[len(all)-n:]
	}
	return slices.Clone(all), nil
}

// ConversationLog é o fake em memória de gobotlib.ConversationLog.
type ConversationLog struct {
	failer
	mu    sync.Mutex
	items map[string][]gobotlib.Entry
}

// NewConversationLog cria o registro.
func NewConversationLog() *ConversationLog {
	return &ConversationLog{items: map[string][]gobotlib.Entry{}}
}

// FailNext faz as próximas n chamadas devolverem err.
func (l *ConversationLog) FailNext(n int, err error) { l.fail(n, err) }

// Append implementa gobotlib.ConversationLog, idempotente por Entry.ID.
func (l *ConversationLog) Append(_ context.Context, e gobotlib.Entry) error {
	if err := l.take(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if slices.ContainsFunc(l.items[e.ConversationKey], func(x gobotlib.Entry) bool { return x.ID == e.ID }) {
		return nil
	}
	l.items[e.ConversationKey] = append(l.items[e.ConversationKey], e)
	return nil
}

// Entries devolve as entradas gravadas da conversa, em ordem.
func (l *ConversationLog) Entries(key string) []gobotlib.Entry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.items[key])
}

// SubmissionSink é o fake em memória de gobotlib.SubmissionSink.
type SubmissionSink struct {
	failer
	mu    sync.Mutex
	subs  []gobotlib.Submission
	calls int
}

// NewSubmissionSink cria o sink.
func NewSubmissionSink() *SubmissionSink { return &SubmissionSink{} }

// FailNext faz as próximas n chamadas devolverem err.
func (s *SubmissionSink) FailNext(n int, err error) { s.fail(n, err) }

// Submit implementa gobotlib.SubmissionSink, idempotente por SessionID.
func (s *SubmissionSink) Submit(_ context.Context, sub gobotlib.Submission) error {
	if err := s.take(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if slices.ContainsFunc(s.subs, func(x gobotlib.Submission) bool { return x.SessionID == sub.SessionID }) {
		return nil
	}
	s.subs = append(s.subs, sub)
	return nil
}

// Submissions devolve os forms gravados (sem duplicatas por SessionID).
func (s *SubmissionSink) Submissions() []gobotlib.Submission {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.subs)
}

// Calls devolve quantas vezes Submit foi chamado, com ou sem duplicata.
func (s *SubmissionSink) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// Sender é o fake em memória de gobotlib.Sender.
type Sender struct {
	failer
	mu   sync.Mutex
	caps gobotlib.Capabilities
	sent []gobotlib.OutboundMessage
	wake chan struct{}
}

// NewSender cria o sender com as capacidades informadas.
func NewSender(caps gobotlib.Capabilities) *Sender {
	return &Sender{caps: caps, wake: make(chan struct{})}
}

// WaitSent bloqueia, sem relógio, até haver ao menos n mensagens enviadas.
func (s *Sender) WaitSent(n int) {
	for {
		s.mu.Lock()
		if len(s.sent) >= n {
			s.mu.Unlock()
			return
		}
		w := s.wake
		s.mu.Unlock()
		<-w
	}
}

// FailNext faz os próximos n envios devolverem err (use erros Retryable para testar o retry).
func (s *Sender) FailNext(n int, err error) { s.fail(n, err) }

// Send implementa gobotlib.Sender; respeita o contexto.
func (s *Sender) Send(ctx context.Context, out gobotlib.OutboundMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.take(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, out)
	close(s.wake)
	s.wake = make(chan struct{})
	return nil
}

// Capabilities implementa gobotlib.Sender.
func (s *Sender) Capabilities() gobotlib.Capabilities { return s.caps }

// Sent devolve as mensagens enviadas, em ordem.
func (s *Sender) Sent() []gobotlib.OutboundMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.sent)
}

// Knowledge é o fake de gobotlib.KnowledgeBase: devolve sempre os mesmos trechos.
type Knowledge struct {
	failer
	Snippets []gobotlib.Snippet
}

// NewKnowledge cria a base com os trechos informados.
func NewKnowledge(snips ...gobotlib.Snippet) *Knowledge { return &Knowledge{Snippets: snips} }

// FailNext faz as próximas n buscas devolverem err.
func (k *Knowledge) FailNext(n int, err error) { k.fail(n, err) }

// Search implementa gobotlib.KnowledgeBase.
func (k *Knowledge) Search(_ context.Context, _ string, limit int) ([]gobotlib.Snippet, error) {
	if err := k.take(); err != nil {
		return nil, err
	}
	if limit > 0 && limit < len(k.Snippets) {
		return slices.Clone(k.Snippets[:limit]), nil
	}
	return slices.Clone(k.Snippets), nil
}
