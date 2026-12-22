package flow_test

import (
	"errors"
	"testing"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
)

type Dados struct{ Nome string }

func newForm() form.Form {
	return form.New[Dados]("d", form.String("nome", func(d *Dados) *string { return &d.Nome }, form.Ask("ask.nome")))
}

func TestNewValidation(t *testing.T) {
	bad := form.New[Dados]("d") // sem campos
	tests := []struct {
		name string
		opts []flow.Option
		fl   string
		ok   bool
	}{
		{"com form", []flow.Option{flow.WithForm(newForm())}, "f", true},
		{"sem nome", []flow.Option{flow.WithForm(newForm())}, " ", false},
		{"sem form nem agente", nil, "f", false},
		{"goal guiado sem form", []flow.Option{flow.WithGoal(flow.Goal{Mode: flow.ModeGuided})}, "f", false},
		{"só agente", []flow.Option{flow.WithGoal(flow.Goal{Mode: flow.ModeAgent})}, "f", true},
		{"form inválido", []flow.Option{flow.WithForm(bad)}, "f", false},
		{"faixas inválidas", []flow.Option{flow.WithForm(newForm()), flow.WithDecisionBands(map[string]decision.Bands{"rota": {Act: 0.1, Reject: 0.9}})}, "f", false},
	}
	for _, tc := range tests {
		_, err := flow.New(tc.fl, tc.opts...)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", tc.name, err)
		}
		if err != nil && !errors.Is(err, domain.ErrInvalidConfig) {
			t.Errorf("%s: deveria envolver ErrInvalidConfig: %v", tc.name, err)
		}
	}
}

func TestTriggersAndGoal(t *testing.T) {
	f, err := flow.New("f", flow.WithForm(newForm()), flow.WithTrigger(flow.Keyword("cadastro", "")), flow.WithGreeting("hello"),
		flow.WithDecisionBands(map[string]decision.Bands{"rota": {Act: 0.9, Reject: 0.5}}),
		flow.WithDecisionBands(map[string]decision.Bands{"frustracao": {Act: 0.9, Reject: 0.5}}),
		flow.WithGoal(flow.Goal{OpenTask: true, Done: func(s domain.Session) bool { return s.State == domain.StateConfirming }}))
	if err != nil {
		t.Fatal(err)
	}
	in := domain.InboundMessage{Content: domain.Text{Body: "Quero fazer meu CADASTRO"}}
	if !f.Matches(in) || f.IsDefault() || len(f.Bands) != 2 || f.Greeting != "hello" {
		t.Fatal("gatilho")
	}
	if f.Matches(domain.InboundMessage{Content: domain.Text{Body: "oi"}}) {
		t.Fatal("não deveria casar")
	}
	if !f.OpenTaskAllowed() || f.UsesAgent() || !f.Done(domain.Session{State: domain.StateConfirming}) || f.Done(domain.Session{}) {
		t.Fatal("goal")
	}
	g, _ := flow.New("g", flow.WithForm(newForm()))
	if !g.IsDefault() || g.OpenTaskAllowed() || g.Done(domain.Session{}) || g.Matches(in) {
		t.Fatal("fluxo padrão")
	}
}
