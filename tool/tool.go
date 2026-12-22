// Package tool define as ferramentas do modo agente: a interface Tool, o
// registro e o ToolExecutor (seção 13.3).
//
// Não existe ferramenta de gravação: o form só é submetido pelo botão
// "Confirmar", no caminho programado.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
)

// Spec descreve uma ferramenta.
type Spec struct {
	Name        string
	Description string
	// Schema é o JSON Schema dos argumentos (subconjunto: type, properties,
	// required, enum, items, additionalProperties, minLength, minimum, maximum).
	// Vazio aceita qualquer objeto.
	Schema json.RawMessage
	// Terminal indica que a ferramenta encerra o turno.
	Terminal bool
	// States restringe os estados da sessão em que a ferramenta é oferecida;
	// vazio permite todos.
	States []domain.State
}

// Call é uma chamada validada, entregue à ferramenta.
type Call struct {
	ID   string
	Name string
	Args json.RawMessage
	// IdempotencyKey é "{id da mensagem}#{índice da chamada}". Ferramentas com
	// efeito externo devem usá-la para não repetir o efeito num reprocessamento.
	IdempotencyKey string
}

// Context é o contexto de execução de uma ferramenta.
type Context struct {
	Session *domain.Session
	Message domain.InboundMessage
	// Form é o form do fluxo atual (nil em fluxos sem form).
	Form form.Form
}

// Result é o resultado de uma ferramenta.
type Result struct {
	// Content é devolvido ao modelo (tamanho limitado pelo executor).
	Content string
	// IsError indica que a ferramenta falhou; o modelo recebe o erro e pode tentar de novo.
	IsError bool
	// Replies são mensagens ao usuário (ferramentas de comunicação e controle).
	Replies []message.Message
	// End encerra o turno, mesmo que Spec.Terminal seja falso.
	End bool
}

// Tool é uma ferramenta do modo agente.
type Tool interface {
	// Spec descreve a ferramenta.
	Spec() Spec
	// Execute roda a ferramenta. Um erro Go é devolvido ao modelo como resultado
	// com IsError; ele não derruba o turno.
	Execute(ctx context.Context, tc Context, call Call) (Result, error)
}

// Preconditioner é implementada por ferramentas com pré-condições avaliadas
// pelo código antes de executar.
type Preconditioner interface {
	// Precondition devolve erro se a chamada não pode ser executada agora.
	Precondition(tc Context, call Call) error
}

// Registry guarda as ferramentas por nome.
type Registry struct {
	order []string
	byKey map[string]Tool
}

// NewRegistry cria o registro; nomes duplicados ou vazios são erro.
func NewRegistry(tools ...Tool) (*Registry, error) {
	r := &Registry{byKey: map[string]Tool{}}
	for _, t := range tools {
		if t == nil {
			return nil, fmt.Errorf("%w: ferramenta nula", domain.ErrInvalidConfig)
		}
		n := t.Spec().Name
		if n == "" {
			return nil, fmt.Errorf("%w: ferramenta sem nome", domain.ErrInvalidConfig)
		}
		if _, dup := r.byKey[n]; dup {
			return nil, fmt.Errorf("%w: ferramenta %q duplicada", domain.ErrInvalidConfig, n)
		}
		r.byKey[n] = t
		r.order = append(r.order, n)
	}
	return r, nil
}

// Get devolve uma ferramenta pelo nome.
func (r *Registry) Get(name string) (Tool, bool) { t, ok := r.byKey[name]; return t, ok }

// Names devolve os nomes na ordem de registro.
func (r *Registry) Names() []string { return slices.Clone(r.order) }

// Allowed devolve as especificações oferecidas ao modelo: as da allowlist
// (vazia = todas) que valem para o estado.
func (r *Registry) Allowed(allow []string, state domain.State) []llm.ToolSpec {
	var out []llm.ToolSpec
	for _, n := range r.order {
		if ok, _ := r.permitted(n, allow, state); !ok {
			continue
		}
		sp := r.byKey[n].Spec()
		schema := sp.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		out = append(out, llm.ToolSpec{Name: sp.Name, Description: sp.Description, Schema: schema})
	}
	return out
}

func (r *Registry) permitted(name string, allow []string, state domain.State) (bool, string) {
	t, ok := r.byKey[name]
	if !ok {
		return false, "ferramenta desconhecida"
	}
	if len(allow) > 0 && !slices.Contains(allow, name) {
		return false, "ferramenta fora da allowlist"
	}
	if st := t.Spec().States; len(st) > 0 && !slices.Contains(st, state) {
		return false, "ferramenta não permitida neste estado"
	}
	return true, ""
}
