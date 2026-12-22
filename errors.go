package gobotlib

import "github.com/np-d/gobotlib/internal/domain"

// Erros sentinela da lib. Sempre são envolvidos com %w; use errors.Is.
var (
	// ErrVersionConflict: a sessão foi alterada por outro processo (transitório).
	ErrVersionConflict = domain.ErrVersionConflict
	// ErrNoFlow: nenhum fluxo disponível.
	ErrNoFlow = domain.ErrNoFlow
	// ErrMaxSteps: o agente estourou o limite de passos do turno.
	ErrMaxSteps = domain.ErrMaxSteps
	// ErrInvalidConfig: combinação inválida de configuração.
	ErrInvalidConfig = domain.ErrInvalidConfig
	// ErrInvalidMessage: mensagem malformada.
	ErrInvalidMessage = domain.ErrInvalidMessage
	// ErrEmptyBatch: lote sem mensagens.
	ErrEmptyBatch = domain.ErrEmptyBatch
	// ErrMixedConversations: lote com mensagens de conversas diferentes.
	ErrMixedConversations = domain.ErrMixedConversations
	// ErrDecisionUnavailable: a camada de decisão falhou ou estourou o tempo.
	ErrDecisionUnavailable = domain.ErrDecisionUnavailable
	// ErrRefused: resposta de decisão recusada ou ausente (falha fechada).
	ErrRefused = domain.ErrRefused
	// ErrInvalidDraft: o rascunho não passa na validação do form.
	ErrInvalidDraft = domain.ErrInvalidDraft
	// ErrUnknownMessage: chave inexistente no catálogo de mensagens.
	ErrUnknownMessage = domain.ErrUnknownMessage
	// ErrLockLost: o lock da conversa expirou durante o processamento (transitório).
	ErrLockLost = domain.ErrLockLost
)
