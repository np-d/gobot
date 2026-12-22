package gobotlibtest

import (
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/form/validate"
)

// Cadastro é o form de exemplo usado nas suítes de contrato e nos testes da lib:
// nome, e-mail e cidade.
type Cadastro struct {
	Nome   string
	Email  string
	Cidade string
}

// CadastroBands são as faixas dos campos do form de exemplo.
func CadastroBands() decision.Bands { return decision.Bands{Act: 0.9, Reject: 0.6} }

// CadastroForm devolve a definição do form de exemplo, com acessores tipados e
// faixas por campo. A cidade usa VerifySkipOnAct e as demais, VerifyAlways.
func CadastroForm() *form.Definition[Cadastro] {
	return form.New[Cadastro]("cadastro",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Describe("nome completo"), form.Bands(CadastroBands()), form.Label("Nome")),
		form.String("email", func(c *Cadastro) *string { return &c.Email }, form.Ask("ask.email"), form.Describe("e-mail"), form.Validate(validate.Email), form.Bands(CadastroBands()), form.Label("E-mail")),
		form.String("cidade", func(c *Cadastro) *string { return &c.Cidade }, form.Ask("ask.cidade"), form.Describe("cidade onde mora"), form.Bands(decision.Bands{Act: 0.85, Reject: 0.5}), form.Verify(form.VerifySkipOnAct), form.Label("Cidade")),
		form.Confirm("confirm.summary"),
	)
}

// CadastroFlowBands são as faixas das perguntas de fluxo do fluxo de exemplo.
func CadastroFlowBands() map[string]decision.Bands {
	return map[string]decision.Bands{
		decision.QRoute:       {Act: 0.9, Reject: 0.6},
		decision.QHasValue:    {Act: 0.8, Reject: 0.5},
		decision.QFieldToFix:  {Act: 0.8, Reject: 0.5},
		decision.QFrustration: {Act: 0.9, Reject: 0.5},
		decision.QExactValue:  {Act: 0.9, Reject: 0.6},
	}
}

// CadastroFlow devolve o fluxo de exemplo (form + faixas das perguntas de fluxo).
func CadastroFlow(t testing.TB, opts ...flow.Option) flow.Flow {
	t.Helper()
	opts = append([]flow.Option{flow.WithForm(CadastroForm()), flow.WithDecisionBands(CadastroFlowBands())}, opts...)
	f, err := flow.New("cadastro", opts...)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// UseCadastroCatalog define no catálogo do kit as perguntas do form de exemplo.
func (k *Kit) UseCadastroCatalog() {
	k.Catalog.Set("ask.nome", "Qual é o seu nome?")
	k.Catalog.Set("ask.email", "Qual é o seu e-mail?")
	k.Catalog.Set("ask.cidade", "Em que cidade você mora?")
}

// NewCadastroBot monta um Bot com o fluxo de exemplo, os fakes do kit e o motor
// informado (nil = programado).
func NewCadastroBot(t testing.TB, k *Kit, eng engine.Engine, extra ...gobotlib.Option) *gobotlib.Bot {
	t.Helper()
	k.UseCadastroCatalog()
	opts := append(k.Options(), gobotlib.WithFlows(CadastroFlow(t)))
	if eng != nil {
		opts = append(opts, gobotlib.WithEngine(eng))
	}
	bot, err := gobotlib.New(k.Sessions, append(opts, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	return bot
}

// NewCadastroHarness monta kit, Bot e Harness do fluxo de exemplo.
func NewCadastroHarness(t *testing.T, eng engine.Engine, extra ...gobotlib.Option) (*Harness, *Kit, *gobotlib.Bot) {
	t.Helper()
	k := NewKit()
	bot := NewCadastroBot(t, k, eng, extra...)
	return NewHarness(t, bot, WithKit(k), WithFlows(CadastroFlow(t))), k, bot
}
