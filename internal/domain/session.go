package domain

import (
	"context"
	"encoding/json"
	"slices"
	"time"
)

// State é o estado do ciclo de vida da sessão (seção 9.2).
type State string

// Estados da sessão.
const (
	StateCollecting State = "collecting"
	StateConfirming State = "confirming"
	StateCompleted  State = "completed"
	StateCancelled  State = "cancelled"
)

// TranscriptEntry é o resumo de uma chamada de ferramenta do modo agente.
type TranscriptEntry struct {
	Tool    string    `json:"tool"`
	Summary string    `json:"summary"`
	At      time.Time `json:"at"`
}

// PendingValue é um valor provisório (faixa BandConfirm) que aguarda a
// confirmação do usuário. Ele já passou por parse e validadores, mas ainda
// não está no rascunho.
type PendingValue struct {
	Field string `json:"field"`
	Value string `json:"value"`
}

// Session é o estado neutro de uma conversa. Todos os motores leem e
// escrevem este mesmo formato, para que o híbrido troque de motor no meio
// da conversa. A sessão expira pelo TTL; o rascunho não é gravado em outro
// lugar.
type Session struct {
	// ID identifica a sessão de forma determinística (chave da conversa +
	// ID da mensagem que iniciou o fluxo). É a chave de idempotência do
	// SubmissionSink.
	ID              string
	ConversationKey string
	FlowName        string
	State           State
	// Started indica que a primeira mensagem do fluxo já foi tratada.
	Started      bool
	CurrentField string
	// Draft é a struct tipada do form, serializada em JSON.
	Draft json.RawMessage
	// FilledFields lista os campos já preenchidos e validados.
	FilledFields []string
	// PendingValue guarda um valor provisório aguardando confirmação.
	PendingValue *PendingValue
	// AwaitingCancel indica que o usuário foi perguntado se quer cancelar.
	AwaitingCancel bool
	Attempts       int
	// LLMFailures conta as falhas consecutivas do LLM.
	LLMFailures int
	// LockedToProgrammed vira true ao atingir o limite de falhas do LLM.
	LockedToProgrammed bool
	// DecisionFailures conta falhas consecutivas da camada de decisão (usado
	// pela política de escalonamento do híbrido).
	DecisionFailures int
	// InAgent indica que o modo agente conduz a conversa (goal aberto).
	InAgent bool
	// Version é o controle de concorrência otimista, mantido pelo SessionStore.
	Version       int64
	LastMessageID string
	// PendingReplies guarda as respostas do último turno, devolvidas se o
	// mesmo lote for reprocessado.
	PendingReplies []OutboundMessage
	LastEngine     string
	Transcript     []TranscriptEntry
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// Active informa se a sessão ainda está em andamento.
func (s Session) Active() bool {
	return s.State == StateCollecting || s.State == StateConfirming
}

// IsFilled informa se o campo já foi preenchido.
func (s Session) IsFilled(field string) bool { return slices.Contains(s.FilledFields, field) }

// MarkFilled registra o campo como preenchido (sem duplicar).
func (s *Session) MarkFilled(field string) {
	if !s.IsFilled(field) {
		s.FilledFields = append(s.FilledFields, field)
	}
}

// Unfill remove o campo da lista de preenchidos.
func (s *Session) Unfill(field string) {
	s.FilledFields = slices.DeleteFunc(slices.Clone(s.FilledFields), func(f string) bool { return f == field })
}

// Clone devolve uma cópia profunda dos campos mutáveis da sessão.
func (s Session) Clone() Session {
	c := s
	c.Draft = slices.Clone(s.Draft)
	c.FilledFields = slices.Clone(s.FilledFields)
	c.PendingReplies = slices.Clone(s.PendingReplies)
	c.Transcript = slices.Clone(s.Transcript)
	if s.PendingValue != nil {
		p := *s.PendingValue
		c.PendingValue = &p
	}
	return c
}

// Event é um fato relevante ocorrido durante o turno, entregue aos hooks.
type Event struct {
	Name            string
	ConversationKey string
	MessageID       string
	Fields          map[string]string
}

// Nomes dos eventos emitidos pela lib.
const (
	EventMessageReceived = "message_received"
	EventFlowStarted     = "flow_started"
	EventFieldAccepted   = "field_accepted"
	EventFieldRejected   = "field_rejected"
	EventFormSubmitted   = "form_submitted"
	EventCancelled       = "cancelled"
	EventHandoff         = "handoff"
	EventFallback        = "fallback"
	EventDecision        = "decision"
	EventLLMLockedOut    = "llm_locked_out"
	EventHistoryFailed   = "history_failed"
	EventLogFailed       = "log_failed"
	EventReplayed        = "replayed"
)

// Submission é o form confirmado, entregue ao SubmissionSink.
type Submission struct {
	SessionID       string
	ConversationKey string
	FlowName        string
	// Form é a struct tipada e validada do form (o tipo T da definição).
	Form        any
	SubmittedAt time.Time
}

// Result é o resultado de um turno. Quem entrega as respostas é o runtime
// ou a aplicação.
type Result struct {
	Messages   []OutboundMessage
	Submission *Submission
	Events     []Event
}

// Direction indica o sentido de uma entrada da conversa.
type Direction string

// Sentidos possíveis.
const (
	DirectionIn  Direction = "in"
	DirectionOut Direction = "out"
)

// Entry é uma entrada do histórico ou do registro permanente da conversa.
type Entry struct {
	// ID é o ID da mensagem (entrada) ou o ID determinístico da resposta.
	ID              string
	ConversationKey string
	Direction       Direction
	Text            string
	At              time.Time
	Inbound         *InboundMessage
	Outbound        *OutboundMessage
}

// Snippet é um trecho devolvido pela KnowledgeBase.
type Snippet struct {
	Title string
	Text  string
	Score float64
}

// KnowledgeBase é a porta de busca (RAG) usada pela ação "duvida".
type KnowledgeBase interface {
	// Search devolve até limit trechos relevantes para a pergunta.
	Search(ctx context.Context, query string, limit int) ([]Snippet, error)
}

// Clock é a fonte de tempo injetável.
type Clock interface{ Now() time.Time }

// SystemClock é o Clock do relógio real.
type SystemClock struct{}

// Now devolve a hora atual.
func (SystemClock) Now() time.Time { return time.Now() }
