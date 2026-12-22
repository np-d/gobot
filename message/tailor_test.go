package message_test

import (
	"context"
	"errors"
	"testing"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
)

type stubLLM struct {
	turn llm.ModelTurn
	err  error
}

func (s stubLLM) Next(context.Context, llm.ModelRequest) (llm.ModelTurn, error) { return s.turn, s.err }

type stubDecision struct {
	p   float64
	err error
}

func (s stubDecision) Decide(_ context.Context, req decision.Request) (decision.Response, error) {
	if s.err != nil {
		return decision.Response{}, s.err
	}
	a := map[string]decision.Answer{}
	for k, q := range req.Questions {
		a[k] = decision.Answer{Kind: q.Kind, P: s.p}
	}
	return decision.Response{Answers: a}, nil
}

func TestTailorTwoLocks(t *testing.T) {
	bands := decision.Bands{Act: 0.9, Reject: 0.5}
	tests := []struct {
		name string
		llm  stubLLM
		dec  stubDecision
		want string
	}{
		{"ambas as travas passam", stubLLM{turn: llm.ModelTurn{Text: "Oi Ana! Qual o seu e-mail?"}}, stubDecision{p: 0.97}, "Oi Ana! Qual o seu e-mail?"},
		{"trava 1: valor ausente", stubLLM{turn: llm.ModelTurn{Text: "Qual o seu e-mail?"}}, stubDecision{p: 0.97}, "FIXO"},
		{"trava 2: faixa de confirmação não libera", stubLLM{turn: llm.ModelTurn{Text: "Oi Ana!"}}, stubDecision{p: 0.7}, "FIXO"},
		{"trava 2: verificador diz não", stubLLM{turn: llm.ModelTurn{Text: "Oi Ana!"}}, stubDecision{p: 0.02}, "FIXO"},
		{"verificador indisponível", stubLLM{turn: llm.ModelTurn{Text: "Oi Ana!"}}, stubDecision{err: errors.New("x")}, "FIXO"},
		{"erro do LLM", stubLLM{err: errors.New("x")}, stubDecision{p: 1}, "FIXO"},
		{"LLM devolve vazio", stubLLM{}, stubDecision{p: 1}, "FIXO"},
		{"LLM pede ferramenta", stubLLM{turn: llm.ModelTurn{Text: "Oi Ana!", ToolCalls: []llm.ToolCall{{Name: "x"}}}}, stubDecision{p: 1}, "FIXO"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, _ := decision.NewDecider(tc.dec)
			tl, err := message.NewTailor(tc.llm, d, bands)
			if err != nil {
				t.Fatal(err)
			}
			c := message.NewCatalog(message.WithEntries(map[string]string{"k": "FIXO"}), message.WithRewriter(tl))
			out, err := c.Render(context.Background(), message.Message{Key: "k", Mode: message.Tailored, Params: map[string]string{"nome": "Ana"}})
			if err != nil {
				t.Fatal(err)
			}
			if out.Plain() != tc.want {
				t.Fatalf("texto = %q, want %q", out.Plain(), tc.want)
			}
		})
	}
}

func TestTailorLockedAndConfig(t *testing.T) {
	d, _ := decision.NewDecider(stubDecision{p: 1})
	bands := decision.Bands{Act: 0.9, Reject: 0.5}
	tl, _ := message.NewTailor(stubLLM{turn: llm.ModelTurn{Text: "REESCRITO"}}, d, bands)
	if _, ok := tl.Rewrite(context.Background(), message.Message{Mode: message.Locked}, "x"); ok {
		t.Fatal("Locked nunca é reescrita")
	}
	for _, tc := range []struct {
		m llm.Model
		d *decision.Decider
		b decision.Bands
	}{{nil, d, bands}, {stubLLM{}, nil, bands}, {stubLLM{}, d, decision.Bands{}}, {stubLLM{}, d, decision.Bands{Act: 0.1, Reject: 0.9}}} {
		if _, err := message.NewTailor(tc.m, tc.d, tc.b); !errors.Is(err, domain.ErrInvalidConfig) {
			t.Fatalf("err = %v", err)
		}
	}
}
