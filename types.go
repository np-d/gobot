package gobotlib

import "github.com/np-d/gobotlib/internal/domain"

// Tipos de domínio (seção 6). São aliases dos tipos de internal/domain, que
// existem para que os pacotes da lib compartilhem os tipos sem ciclo de import.
type (
	// ChannelID identifica um canal.
	ChannelID = domain.ChannelID
	// Participant identifica o usuário no canal (ID opaco).
	Participant = domain.Participant
	// Content é o conteúdo de uma mensagem recebida (união selada).
	Content = domain.Content
	// Text é uma mensagem de texto.
	Text = domain.Text
	// Media é uma mídia recebida.
	Media = domain.Media
	// ButtonReply é o clique em um botão.
	ButtonReply = domain.ButtonReply
	// ListReply é a escolha em uma lista.
	ListReply = domain.ListReply
	// Unsupported é um conteúdo não suportado.
	Unsupported = domain.Unsupported
	// OutboundContent é o conteúdo de uma resposta (união selada).
	OutboundContent = domain.OutboundContent
	// OutboundText é uma resposta de texto.
	OutboundText = domain.OutboundText
	// OutboundButtons é uma resposta com botões.
	OutboundButtons = domain.OutboundButtons
	// OutboundTemplate é uma resposta por template do canal.
	OutboundTemplate = domain.OutboundTemplate
	// Button é um botão de resposta rápida.
	Button = domain.Button
	// InboundMessage é uma mensagem recebida e normalizada.
	InboundMessage = domain.InboundMessage
	// OutboundMessage é uma resposta a entregar.
	OutboundMessage = domain.OutboundMessage
	// State é o estado do ciclo de vida da sessão.
	State = domain.State
	// Session é o estado neutro da conversa.
	Session = domain.Session
	// PendingValue é um valor provisório aguardando confirmação.
	PendingValue = domain.PendingValue
	// TranscriptEntry é o resumo de uma chamada de ferramenta do agente.
	TranscriptEntry = domain.TranscriptEntry
	// Result é o resultado de um turno.
	Result = domain.Result
	// Event é um fato ocorrido durante o turno.
	Event = domain.Event
	// Submission é o form confirmado, entregue ao SubmissionSink.
	Submission = domain.Submission
	// Entry é uma entrada do histórico ou do registro da conversa.
	Entry = domain.Entry
	// Direction é o sentido de uma entrada da conversa.
	Direction = domain.Direction
	// Snippet é um trecho devolvido pela KnowledgeBase.
	Snippet = domain.Snippet
	// KnowledgeBase é a porta de busca (RAG).
	KnowledgeBase = domain.KnowledgeBase
	// Clock é a fonte de tempo injetável.
	Clock = domain.Clock
	// SystemClock é o Clock do relógio real.
	SystemClock = domain.SystemClock
	// Retryable é implementada por erros transitórios.
	Retryable = domain.Retryable
)

// Estados da sessão.
const (
	// StateCollecting: coletando os campos do form.
	StateCollecting = domain.StateCollecting
	// StateConfirming: aguardando o botão de confirmação.
	StateConfirming = domain.StateConfirming
	// StateCompleted: form confirmado e entregue ao SubmissionSink.
	StateCompleted = domain.StateCompleted
	// StateCancelled: conversa cancelada.
	StateCancelled = domain.StateCancelled
)

// Sentidos das entradas da conversa.
const (
	// DirectionIn: mensagem recebida do usuário.
	DirectionIn = domain.DirectionIn
	// DirectionOut: resposta gerada pelo bot.
	DirectionOut = domain.DirectionOut
)

// Nomes dos eventos emitidos pela lib.
const (
	// EventMessageReceived: mensagem recebida.
	EventMessageReceived = domain.EventMessageReceived
	// EventFlowStarted: um fluxo foi iniciado.
	EventFlowStarted = domain.EventFlowStarted
	// EventFieldAccepted: um campo foi aceito no rascunho.
	EventFieldAccepted = domain.EventFieldAccepted
	// EventFieldRejected: um valor foi recusado.
	EventFieldRejected = domain.EventFieldRejected
	// EventFormSubmitted: o form foi entregue ao SubmissionSink.
	EventFormSubmitted = domain.EventFormSubmitted
	// EventCancelled: a conversa foi cancelada.
	EventCancelled = domain.EventCancelled
	// EventHandoff: a conversa deve ir para atendimento humano.
	EventHandoff = domain.EventHandoff
	// EventFallback: o turno caiu no comportamento programado.
	EventFallback = domain.EventFallback
	// EventDecision: uma decisão foi tomada pela camada de decisão.
	EventDecision = domain.EventDecision
	// EventLLMLockedOut: a conversa travou no motor programado.
	EventLLMLockedOut = domain.EventLLMLockedOut
	// EventHistoryFailed: falha ao gravar no HistoryStore.
	EventHistoryFailed = domain.EventHistoryFailed
	// EventLogFailed: falha ao gravar no ConversationLog.
	EventLogFailed = domain.EventLogFailed
	// EventReplayed: o turno já havia sido processado (idempotência).
	EventReplayed = domain.EventReplayed
)

// OutboundID monta o ID determinístico de uma resposta: "{msg}:{índice}".
func OutboundID(sourceMsgID string, index int) string { return domain.OutboundID(sourceMsgID, index) }

// IsRetryable informa se err (ou algum erro encadeado) é transitório.
func IsRetryable(err error) bool { return domain.IsRetryable(err) }

// MarkRetryable marca err como transitório, preservando a cadeia de erros.
func MarkRetryable(err error) error { return domain.MarkRetryable(err) }
