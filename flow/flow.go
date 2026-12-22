// Package flow define o fluxo: form + goal + modo + gatilhos + faixas das
// perguntas de fluxo (A-07, A-14). O mesmo form pode servir a goals diferentes.
package flow

import (
	"fmt"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
)

// Mode é o modo do interpretador para o goal.
type Mode int

// Modos do goal.
const (
	// ModeGuided: a próxima ação é escolhida por um Choice e o código executa.
	ModeGuided Mode = iota
	// ModeAgent: o LLM conduz o goal com tool calling, num loop do domínio.
	ModeAgent
)

// Goal é o objetivo do interpretador, definido em código. A conclusão é sempre
// Done(session), avaliada pelo código, nunca o modelo dizendo que terminou.
type Goal struct {
	Mode         Mode
	Instructions string
	// Done informa se o goal foi atingido.
	Done func(domain.Session) bool
	// Tools é a allowlist de ferramentas (vazia = todas as registradas).
	Tools []string
	// MaxSteps limita as iterações do agente por turno (0 = padrão do agente).
	MaxSteps int
	// OpenTask permite a ação "tarefa_aberta" no motor guiado.
	OpenTask bool
}

// Trigger decide se uma mensagem inicia o fluxo.
type Trigger func(domain.InboundMessage) bool

// Keyword cria um gatilho por palavras-chave (sem diferenciar maiúsculas).
func Keyword(words ...string) Trigger {
	return func(in domain.InboundMessage) bool {
		t := strings.ToLower(in.PlainText())
		for _, w := range words {
			if w != "" && strings.Contains(t, strings.ToLower(w)) {
				return true
			}
		}
		return false
	}
}

// Flow agrega form, goal, modo e gatilhos.
type Flow struct {
	Name     string
	Form     form.Form
	Goal     *Goal
	Triggers []Trigger
	// Bands são as faixas das perguntas de fluxo (rota, campo_a_corrigir,
	// tem_valor_campo_atual, frustracao...).
	Bands map[string]decision.Bands
	// Greeting é a chave opcional da mensagem de boas-vindas.
	Greeting string
}

// Option configura o fluxo.
type Option func(*Flow)

// WithForm define o form do fluxo.
func WithForm(f form.Form) Option { return func(fl *Flow) { fl.Form = f } }

// WithGoal define o goal do fluxo.
func WithGoal(g Goal) Option { return func(fl *Flow) { fl.Goal = &g } }

// WithTrigger acrescenta um gatilho de início do fluxo.
func WithTrigger(t Trigger) Option { return func(fl *Flow) { fl.Triggers = append(fl.Triggers, t) } }

// WithDecisionBands declara as faixas das perguntas de fluxo. É obrigatória
// quando o fluxo usa o motor guiado ou o híbrido (não há faixa padrão).
func WithDecisionBands(b map[string]decision.Bands) Option {
	return func(fl *Flow) {
		if fl.Bands == nil {
			fl.Bands = map[string]decision.Bands{}
		}
		for k, v := range b {
			fl.Bands[k] = v
		}
	}
}

// WithGreeting define a chave da mensagem enviada antes da primeira pergunta.
func WithGreeting(key string) Option { return func(fl *Flow) { fl.Greeting = key } }

// New cria e valida o fluxo: precisa de nome e de form ou de um goal de agente.
func New(name string, opts ...Option) (Flow, error) {
	fl := Flow{Name: name}
	for _, o := range opts {
		o(&fl)
	}
	if strings.TrimSpace(name) == "" {
		return Flow{}, fmt.Errorf("%w: fluxo sem nome", domain.ErrInvalidConfig)
	}
	if fl.Form == nil && (fl.Goal == nil || fl.Goal.Mode != ModeAgent) {
		return Flow{}, fmt.Errorf("%w: fluxo %q precisa de form ou de um goal em modo agente", domain.ErrInvalidConfig, name)
	}
	if fl.Form != nil {
		if err := fl.Form.Validate(); err != nil {
			return Flow{}, fmt.Errorf("fluxo %q: %w", name, err)
		}
	}
	for k, b := range fl.Bands {
		if err := b.Validate(); err != nil {
			return Flow{}, fmt.Errorf("%w: fluxo %q, pergunta %q: %w", domain.ErrInvalidConfig, name, k, err)
		}
	}
	return fl, nil
}

// Matches informa se algum gatilho aceita a mensagem. Sem gatilhos, o fluxo é
// o padrão e só vale se nenhum outro gatilho casar (ver IsDefault).
func (f Flow) Matches(in domain.InboundMessage) bool {
	for _, t := range f.Triggers {
		if t(in) {
			return true
		}
	}
	return false
}

// IsDefault informa se o fluxo não tem gatilhos.
func (f Flow) IsDefault() bool { return len(f.Triggers) == 0 }

// UsesAgent informa se o goal pede o modo agente.
func (f Flow) UsesAgent() bool { return f.Goal != nil && f.Goal.Mode == ModeAgent }

// OpenTaskAllowed informa se o goal permite a ação tarefa_aberta.
func (f Flow) OpenTaskAllowed() bool { return f.Goal != nil && f.Goal.OpenTask }

// Done avalia a conclusão do goal; sem goal ou sem Done, devolve false.
func (f Flow) Done(s domain.Session) bool {
	return f.Goal != nil && f.Goal.Done != nil && f.Goal.Done(s)
}
