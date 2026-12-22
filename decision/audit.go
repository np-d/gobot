package decision

import (
	"context"
	"time"
)

// AuditRecord é um registro de auditoria. Nunca contém o State nem os valores
// extraídos, que carregam dados do cliente.
type AuditRecord struct {
	// Type é "call" (chamada ao modelo) ou "outcome" (faixa e ação tomada).
	Type      string
	TraceID   string
	RequestID string
	Model     string
	Role      Role
	Questions []string
	// Answers resume as respostas por chave: tipo, recusa e probabilidades.
	Answers map[string]AuditAnswer
	// UsedFallback indica que o modelo de reserva respondeu.
	UsedFallback bool
	Err          string
	Duration     time.Duration
	// Campos de "outcome".
	Key    string
	Band   Band
	Action string
}

// AuditAnswer resume uma resposta sem o valor extraído.
type AuditAnswer struct {
	Kind          Kind
	Refused       bool
	P             float64
	Choice        string
	Probabilities map[string]float64
	HasValue      bool
}

// AuditSink recebe os registros de auditoria.
type AuditSink interface {
	// Record grava o registro. Falhas não devem bloquear o atendimento.
	Record(ctx context.Context, r AuditRecord)
}

func summarize(answers map[string]Answer) map[string]AuditAnswer {
	out := make(map[string]AuditAnswer, len(answers))
	for k, a := range answers {
		out[k] = AuditAnswer{Kind: a.Kind, Refused: a.Refused, P: a.P, Choice: a.Choice, Probabilities: a.Probabilities, HasValue: a.Value != nil}
	}
	return out
}
