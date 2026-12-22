package gobotlibtest

import (
	"context"
	"testing"

	"github.com/np-d/gobotlib/decision"
)

// RunDecisionModelContract roda o contrato de decision.DecisionModel: uma
// resposta por pergunta feita, do tipo pedido, com probabilidades válidas, e
// respeito ao contexto. Adaptadores reais devem ser apontados a um modelo de
// teste (ou a um servidor fake).
func RunDecisionModelContract(t *testing.T, newModel func() decision.DecisionModel) {
	t.Helper()
	req := decision.Request{
		State: decision.State{Message: "oi"},
		Questions: map[string]decision.Question{
			"q1": {Kind: decision.KindNoul, Instructions: "a mensagem é um cumprimento?"},
			"q2": {Kind: decision.KindChoice, Instructions: "qual?", Options: []decision.Option{{ID: "a", Description: "A"}, {ID: "b", Description: "B"}}},
		},
	}
	t.Run("responde só às perguntas feitas e no tipo pedido", func(t *testing.T) {
		resp, err := newModel().Decide(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		for k, a := range resp.Answers {
			q, asked := req.Questions[k]
			if !asked {
				t.Errorf("resposta a pergunta não feita: %q", k)
			}
			if !a.Refused && a.Kind != q.Kind {
				t.Errorf("%s: tipo %v, esperava %v", k, a.Kind, q.Kind)
			}
			if a.P < 0 || a.P > 1 {
				t.Errorf("%s: P fora de [0,1]: %v", k, a.P)
			}
		}
	})
	t.Run("respeita o contexto cancelado", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := newModel().Decide(ctx, req); err == nil {
			t.Fatal("Decide com contexto cancelado deveria falhar")
		}
	})
}
