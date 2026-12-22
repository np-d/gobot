package domain

import "errors"

// Retryable é implementada por erros transitórios, que podem ser repetidos.
type Retryable interface {
	error
	// Retryable informa se a operação pode ser repetida.
	Retryable() bool
}

// IsRetryable informa se err (ou algum erro encadeado) é transitório.
func IsRetryable(err error) bool {
	var r Retryable
	return errors.As(err, &r) && r.Retryable()
}

type retryableError struct{ err error }

func (e retryableError) Error() string   { return e.err.Error() }
func (e retryableError) Unwrap() error   { return e.err }
func (e retryableError) Retryable() bool { return true }

// MarkRetryable marca err como transitório, preservando a cadeia de erros.
func MarkRetryable(err error) error {
	if err == nil {
		return nil
	}
	return retryableError{err}
}

// Error é o tipo dos erros sentinela da lib.
type Error struct {
	msg       string
	retryable bool
}

// Error implementa error.
func (e *Error) Error() string { return e.msg }

// Retryable implementa Retryable.
func (e *Error) Retryable() bool { return e.retryable }

func sentinel(msg string, retryable bool) *Error { return &Error{msg: msg, retryable: retryable} }

// Erros sentinela. Sempre devem ser envolvidos com %w.
var (
	ErrVersionConflict     = sentinel("gobotlib: conflito de versão da sessão", true)
	ErrNoFlow              = sentinel("gobotlib: nenhum fluxo disponível", false)
	ErrMaxSteps            = sentinel("gobotlib: limite de passos do agente atingido", false)
	ErrInvalidConfig       = sentinel("gobotlib: configuração inválida", false)
	ErrInvalidMessage      = sentinel("gobotlib: mensagem inválida", false)
	ErrEmptyBatch          = sentinel("gobotlib: lote vazio", false)
	ErrMixedConversations  = sentinel("gobotlib: lote com conversas diferentes", false)
	ErrDecisionUnavailable = sentinel("gobotlib: camada de decisão indisponível", false)
	ErrRefused             = sentinel("gobotlib: decisão recusada ou ausente", false)
	ErrInvalidDraft        = sentinel("gobotlib: rascunho inválido", false)
	ErrUnknownMessage      = sentinel("gobotlib: mensagem inexistente no catálogo", false)
	ErrLockLost            = sentinel("gobotlib: lock da conversa perdido", true)
)
