package message

import (
	"context"
	"fmt"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
)

// Tailor reescreve mensagens Tailored com o LLM, sob duas travas (seção 11.3):
//
//  1. checagem determinística: todo valor de Params aparece no texto gerado;
//  2. Noul "texto_preserva_fatos" no papel Verifier: só BandAct libera o texto.
//
// Falha em qualquer trava, ou erro do LLM ou do Decider, usa o texto fixo.
type Tailor struct {
	model   llm.Model
	decider *decision.Decider
	bands   decision.Bands
	system  string
}

// NewTailor cria o Tailor. As faixas do verificador são obrigatórias (não há
// faixa padrão global).
func NewTailor(model llm.Model, decider *decision.Decider, bands decision.Bands) (*Tailor, error) {
	if model == nil || decider == nil {
		return nil, fmt.Errorf("%w: Tailor exige LLM e Decider", domain.ErrInvalidConfig)
	}
	if bands.IsZero() {
		return nil, fmt.Errorf("%w: Tailor exige faixas do verificador", domain.ErrInvalidConfig)
	}
	if err := bands.Validate(); err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalidConfig, err)
	}
	return &Tailor{model: model, decider: decider, bands: bands,
		system: "Reescreva a mensagem com um tom natural e cordial, mantendo todas as informações e sem acrescentar nenhuma. Responda apenas com o texto reescrito."}, nil
}

// Rewrite implementa Rewriter.
func (t *Tailor) Rewrite(ctx context.Context, m Message, fixed string) (string, bool) {
	if m.Mode != Tailored {
		return fixed, false
	}
	turn, err := t.model.Next(ctx, llm.ModelRequest{System: t.system, Messages: []llm.Message{{Role: llm.RoleUser, Content: fixed}}})
	if err != nil {
		return fixed, false
	}
	text := strings.TrimSpace(turn.Text)
	if text == "" || len(turn.ToolCalls) > 0 {
		return fixed, false
	}
	for _, v := range m.Params {
		if v != "" && !strings.Contains(text, v) {
			return fixed, false
		}
	}
	answers, err := t.decider.Ask(ctx, decision.RoleVerifier,
		decision.State{Message: "Texto original: " + fixed + "\nTexto reescrito: " + text},
		map[string]decision.Question{decision.QPreservesFacts: {Kind: decision.KindNoul,
			Instructions: "O texto reescrito mantém todas as informações do texto original e não acrescenta nenhuma?"}})
	if err != nil {
		return fixed, false
	}
	if yes, band := decision.EvalNoul(answers[decision.QPreservesFacts], t.bands); !yes || band != decision.BandAct {
		return fixed, false
	}
	return text, true
}
