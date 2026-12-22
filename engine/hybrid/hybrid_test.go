package hybrid_test

import (
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/engine/hybrid"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/gobotlibtest"
)

func newH(t *testing.T, opts ...hybrid.Option) (*gobotlibtest.Harness, *gobotlibtest.Kit) {
	t.Helper()
	h, k, _ := gobotlibtest.NewCadastroHarness(t, hybrid.New(programmed.New(), guided.New(), opts...))
	return h, k
}

func yes(k *gobotlibtest.Kit) {
	for _, f := range []string{"nome", "email", "cidade"} {
		k.Decisions.On("confirma_" + f).Yes(0.97)
	}
}

func TestNoPolicyUsesProgrammed(t *testing.T) {
	h, k := newH(t)
	h.User("oi").ExpectMessage("ask.nome")
	h.User("Maria").ExpectDraft("nome", "Maria")
	if len(k.Decisions.Calls()) != 0 {
		t.Fatal("sem política, nenhuma chamada de decisão")
	}
}

func TestPerFlow(t *testing.T) {
	h, k := newH(t, hybrid.WithPolicy(hybrid.PerFlow(map[string]hybrid.Route{"cadastro": hybrid.Interpreted})))
	yes(k)
	h.User("oi")
	k.Decisions.On("rota").Choose(decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.97)
	h.User("Maria").ExpectDraft("nome", "Maria")
	if !k.Decisions.Asked("rota") {
		t.Fatal("rota interpretada")
	}
	h2, k2 := newH(t, hybrid.WithPolicy(hybrid.PerFlow(map[string]hybrid.Route{"outro": hybrid.Interpreted})))
	h2.User("oi")
	h2.User("Maria").ExpectDraft("nome", "Maria")
	if len(k2.Decisions.Calls()) != 0 {
		t.Fatal("fluxo fora do mapa fica programado")
	}
}

func TestEscalate(t *testing.T) {
	h, k := newH(t, hybrid.WithPolicy(hybrid.Escalate(2)))
	yes(k)
	h.User("oi")
	h.User("Maria")
	h.User("x").ExpectText("e-mail não parece válido")
	h.User("y").ExpectText("e-mail não parece válido")
	if len(k.Decisions.Calls()) != 0 {
		t.Fatal("ainda programado")
	}
	k.Decisions.On("rota").Choose(decision.ActionDoubt, 0.97)
	h.User("como assim?").ExpectText("Não encontrei")
	if !k.Decisions.Asked("rota") {
		t.Fatal("depois de 2 tentativas inválidas, o texto livre vai ao interpretador")
	}
}

func TestPerFieldFromFormDeclarations(t *testing.T) {
	k := gobotlibtest.NewKit()
	k.UseCadastroCatalog()
	f := form.New[gobotlibtest.Cadastro]("c",
		form.String("nome", func(c *gobotlibtest.Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Programmed()),
		form.String("email", func(c *gobotlibtest.Cadastro) *string { return &c.Email }, form.Ask("ask.email"), form.Describe("e-mail"), form.Bands(gobotlibtest.CadastroBands()), form.Interpreted()),
		form.String("cidade", func(c *gobotlibtest.Cadastro) *string { return &c.Cidade }, form.Ask("ask.cidade"), form.Describe("cidade"), form.Bands(gobotlibtest.CadastroBands())))
	fl, err := flow.New("c", flow.WithForm(f), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(fl), gobotlib.WithEngine(hybrid.New(programmed.New(), guided.New(), hybrid.WithPolicy(hybrid.PerField()))))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(fl))
	h.User("oi").ExpectMessage("ask.nome")
	h.User("Maria").ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
	if len(k.Decisions.Calls()) != 0 {
		t.Fatal("campo programado não usa decisão")
	}
	yes(k)
	k.Decisions.On("rota").Choose(decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_email").Extract("m@ex.com", 0.97)
	h.User("m@ex.com").ExpectDraft("email", "m@ex.com")
	if !k.Decisions.Asked("rota") {
		t.Fatal("campo interpretado usa decisão")
	}
	h.User("Campinas").ExpectDraft("cidade", "Campinas") // sem declaração: programado
}

func TestFallbackAfter(t *testing.T) {
	h, k := newH(t, hybrid.WithPolicy(hybrid.FallbackAfter(2), hybrid.PerFlow(map[string]hybrid.Route{"cadastro": hybrid.Interpreted})))
	h.User("oi")
	k.Decisions.FailNext(100, nil)
	h.User("Maria").ExpectEvent(gobotlib.EventFallback).ExpectDraft("nome", "Maria")
	s, _, _ := k.Sessions.Get(t.Context(), h.ConversationKey())
	if s.DecisionFailures < 1 {
		t.Fatalf("DecisionFailures = %d", s.DecisionFailures)
	}
	h.User("m@ex.com").ExpectDraft("email", "m@ex.com")
	n := len(k.Decisions.Calls())
	h.User("Campinas").ExpectDraft("cidade", "Campinas")
	if len(k.Decisions.Calls()) != n {
		t.Fatal("depois de N falhas, o fluxo fica programado")
	}
}

func TestByDecision(t *testing.T) {
	t.Run("mensagem é o valor → programado", func(t *testing.T) {
		h, k := newH(t, hybrid.WithPolicy(hybrid.ByDecision()))
		h.User("oi")
		k.Decisions.On("mensagem_e_o_valor").Yes(0.97)
		h.User("Maria").ExpectDraft("nome", "Maria")
		if k.Decisions.Asked("rota") {
			t.Fatal("programado não passa pelo roteador")
		}
	})
	t.Run("não é o valor → interpretador", func(t *testing.T) {
		h, k := newH(t, hybrid.WithPolicy(hybrid.ByDecision()))
		yes(k)
		h.User("oi")
		k.Decisions.On("mensagem_e_o_valor").No(0.97)
		k.Decisions.On("rota").Choose(decision.ActionAnswerField, 0.97)
		k.Decisions.On("extrai_nome").Extract("Maria", 0.97)
		h.User("meu nome é Maria").ExpectDraft("nome", "Maria")
		if !k.Decisions.Asked("rota") {
			t.Fatal("interpretado")
		}
	})
	t.Run("incerto ou indisponível → programado", func(t *testing.T) {
		h, k := newH(t, hybrid.WithPolicy(hybrid.ByDecision()))
		h.User("oi")
		k.Decisions.On("mensagem_e_o_valor").Yes(0.5)
		h.User("Maria").ExpectDraft("nome", "Maria")
		k.Decisions.FailNext(1, nil)
		h.User("m@ex.com").ExpectDraft("email", "m@ex.com")
	})
	t.Run("exige a pergunta nas faixas do fluxo", func(t *testing.T) {
		k := gobotlibtest.NewKit()
		k.UseCadastroCatalog()
		fl, _ := flow.New("c", flow.WithForm(gobotlibtest.CadastroForm()), flow.WithDecisionBands(map[string]decision.Bands{}))
		_, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(fl), gobotlib.WithEngine(hybrid.New(programmed.New(), guided.New(), hybrid.WithPolicy(hybrid.ByDecision()))))...)
		if err == nil {
			t.Fatal("deveria exigir a faixa de mensagem_e_o_valor")
		}
	})
}

func TestButtonsStillWorkAndRequirements(t *testing.T) {
	h, k := newH(t, hybrid.WithPolicy(hybrid.PerFlow(map[string]hybrid.Route{"cadastro": hybrid.Interpreted})))
	yes(k)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.97)
	k.Decisions.On("extrai_email").Extract("m@ex.com", 0.97)
	k.Decisions.On("extrai_cidade").Extract("Campinas", 0.97)
	h.User("Maria m@ex.com Campinas").ExpectState(gobotlib.StateConfirming)
	h.Confirm().ExpectSubmissions(1)
	r := engine.RequirementsOf(hybrid.New(programmed.New(), guided.New(), hybrid.WithPolicy(hybrid.ByDecision())))
	if !r.Decider {
		t.Fatalf("requisitos = %+v", r)
	}
	if hybrid.New(programmed.New(), guided.New()).String() == "" {
		t.Fatal("String vazio")
	}
}
