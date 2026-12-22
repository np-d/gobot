package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/np-d/gobotlib"
)

// Tipos de envelope.
const (
	// KindInbound carrega uma mensagem do usuário.
	KindInbound = "inbound"
	// KindOutbound carrega uma resposta a entregar.
	KindOutbound = "outbound"
)

// Envelope é a unidade transportada pelas filas e pelo buffer. Meta carrega
// metadados, como o contexto de trace, propagado do webhook até o envio.
type Envelope struct {
	// ID é o ID da mensagem na fila; preenchido pelo adaptador ao consumir.
	ID   string `json:"-"`
	Kind string `json:"kind"`
	// Meta são metadados (ex.: traceparent), copiados de uma etapa à seguinte.
	Meta map[string]string `json:"meta,omitempty"`
	// ReceivedAt é a hora em que o Processor recebeu a mensagem (debounce).
	ReceivedAt time.Time                 `json:"received_at,omitempty"`
	Inbound    *gobotlib.InboundMessage  `json:"inbound,omitempty"`
	Outbound   *gobotlib.OutboundMessage `json:"outbound,omitempty"`
	// Error é o último erro de envio, preenchido ao ir para a dead letter.
	Error string `json:"error,omitempty"`
}

// Encode serializa o envelope em JSON, para uso como payload da fila.
func (e Envelope) Encode() ([]byte, error) { return json.Marshal(e) }

// DecodeEnvelope reconstrói o envelope a partir do payload da fila.
func DecodeEnvelope(payload []byte) (Envelope, error) {
	var e Envelope
	if err := json.Unmarshal(payload, &e); err != nil {
		return Envelope{}, fmt.Errorf("runtime: envelope inválido: %w", err)
	}
	if e.Kind != KindInbound && e.Kind != KindOutbound {
		return Envelope{}, fmt.Errorf("runtime: envelope de tipo desconhecido %q", e.Kind)
	}
	return e, nil
}

type metaKey struct{}

// WithMeta devolve um contexto que carrega os metadados (ex.: trace) a serem
// copiados para os envelopes publicados.
func WithMeta(ctx context.Context, meta map[string]string) context.Context {
	return context.WithValue(ctx, metaKey{}, maps.Clone(meta))
}

// MetaFrom devolve os metadados do contexto.
func MetaFrom(ctx context.Context) map[string]string {
	m, _ := ctx.Value(metaKey{}).(map[string]string)
	return maps.Clone(m)
}
