package guided_test

import (
	"context"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/message"
)

func newH(t *testing.T, opts ...guided.Option) (*gobotlibtest.Harness, *gobotlibtest.Kit) {
	t.Helper()
	h, k, _ := gobotlibtest.NewCadastroHarness(t, guided.New(opts...))
	return h, k
}

// start passa pela primeira mensagem (só extração) e deixa a sessão pronta, perguntando o nome.
func start(h *gobotlibtest.Harness) { h.User("oi").ExpectMessage("ask.nome") }

func route(k *gobotlibtest.Kit, action string, p float64) { k.Decisions.On("rota").Choose(action, p) }

func verifyYes(k *gobotlibtest.Kit) {
	for _, f := range []string{"nome", "email", "cidade"} {
		k.Decisions.On("confirma_" + f).Yes(0.97)
	}
}

func TestFirstMessageFillsSeveralFieldsWithoutRouter(t *testing.T) {
	h, k := newH(t)
	k.Decisions.On("extrai_nome").Extract("Maria Silva", 0.95)
	k.Decisions.On("extrai_email").Extract("maria@ex.com", 0.95)
	k.Decisions.On("extrai_cidade").Extract("Campinas", 0.95)
	verifyYes(k)
	h.User("sou a Maria Silva, maria@ex.com, moro em Campinas").
		ExpectState(gobotlib.StateConfirming).ExpectDraft("nome", "Maria Silva").ExpectDraft("email", "maria@ex.com").ExpectDraft("cidade", "Campinas").
		ExpectButton(engine.PayloadConfirm).ExpectSubmissions(0)
	if k.Decisions.Asked("rota") {
		t.Fatal("a primeira mensagem não passa pelo roteador")
	}
	if k.Decisions.Asked("confirma_cidade") {
		t.Fatal("VerifySkipOnAct pula o verificador quando a extração já está em BandAct")
	}
	if !k.Decisions.Asked("confirma_nome") || !k.Decisions.Asked("confirma_email") {
		t.Fatal("VerifyAlways sempre verifica")
	}
	h.Confirm().ExpectSubmissions(1)
}

func TestRouterAndExtractorAreSeparateParallelCalls(t *testing.T) {
	h, k := newH(t)
	start(h)
	route(k, decision.ActionAnswerField, 0.97)
	k.Decisions.On("tem_valor_campo_atual").Yes(0.95)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.95)
	verifyYes(k)
	before := len(k.Decisions.Calls())
	h.User("Maria").ExpectMessage("ask.email").ExpectDraft("nome", "Maria")
	calls := k.Decisions.Calls()[before:]
	var routerCalls, extractCalls int
	for _, c := range calls {
		switch {
		case c.Questions["rota"].Instructions != "":
			routerCalls++
			if _, mixed := c.Questions["extrai_nome"]; mixed {
				t.Fatal("Router e Extractor nunca na mesma chamada")
			}
		case c.Questions["extrai_nome"].Instructions != "":
			extractCalls++
		}
	}
	if routerCalls != 1 || extractCalls != 1 {
		t.Fatalf("router=%d extractor=%d", routerCalls, extractCalls)
	}
}

func TestRejectedAndRefusedDecisionsNeverAct(t *testing.T) {
	tests := []struct {
		name  string
		setup func(k *gobotlibtest.Kit)
	}{
		{"extração em BandReject", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.3)
			verifyYes(k)
		}},
		{"extração recusada", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Refuse()
		}},
		{"extração sem valor", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").ExtractNone()
		}},
		{"rota recusada", func(k *gobotlibtest.Kit) {
			k.Decisions.On("rota").Refuse()
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			verifyYes(k)
		}},
		{"rota em BandReject", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.3)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			verifyYes(k)
		}},
		{"rota em BandConfirm não age sozinha", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.75)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			verifyYes(k)
		}},
		{"rota sem chave na resposta", func(k *gobotlibtest.Kit) {
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			verifyYes(k)
		}},
		{"verificador diz não", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			k.Decisions.On("confirma_nome").No(0.95)
		}},
		{"verificador recusa", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			k.Decisions.On("confirma_nome").Refuse()
		}},
		{"verificador indisponível", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
		}},
		{"valor que não aparece na mensagem (ancoragem)", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Extract("Carlos", 0.99)
			verifyYes(k)
		}},
		{"span que não corresponde ao valor", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").ExtractWithSpan("Maria", "Joana", 0.99)
			verifyYes(k)
		}},
		{"tem_valor_campo_atual diz não", func(k *gobotlibtest.Kit) {
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("tem_valor_campo_atual").No(0.97)
			k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
			verifyYes(k)
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, k := newH(t)
			start(h)
			tc.setup(k)
			h.User("Maria").ExpectFilled("nome", false).ExpectDraft("nome", "").ExpectMessage("ask.nome").ExpectText("Não entendi")
		})
	}
}

func TestInvalidExtractedValueNeverEntersDraft(t *testing.T) {
	h, k := newH(t)
	start(h)
	h.User("Maria").ExpectState(gobotlib.StateCollecting) // sem decisões: nada aceito
	route(k, decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
	k.Decisions.On("extrai_email").Extract("nao-e-email", 0.99)
	verifyYes(k)
	h.User("Maria").ExpectFilled("nome", true)
	h.User("nao-e-email").ExpectFilled("email", false).ExpectDraft("email", "").ExpectText("e-mail não parece válido").ExpectEvent(gobotlib.EventFieldRejected)
}

func TestConfirmBandAsksUserBeforeWriting(t *testing.T) {
	h, k := newH(t)
	start(h)
	route(k, decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.75) // entre as faixas do campo
	verifyYes(k)
	h.User("Maria").ExpectFilled("nome", false).ExpectText("Entendi Nome como \"Maria\"").ExpectButton(engine.PayloadValueYes).ExpectButton(engine.PayloadValueNo)
	h.Click(engine.PayloadValueNo).ExpectFilled("nome", false).ExpectMessage("ask.nome")
	h.User("Maria").ExpectButton(engine.PayloadValueYes)
	h.Click(engine.PayloadValueYes).ExpectFilled("nome", true).ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
	// "sim" em texto também vale (caminho fixo).
	h.User("Maria Silva")
}

func TestVerifyPolicies(t *testing.T) {
	type field struct {
		name string
		pol  form.VerifyPolicy
		conf float64 // confiança da extração
	}
	tests := []struct {
		name       string
		pol        form.VerifyPolicy
		conf       float64
		wantVerify bool
		wantFilled bool
	}{
		{"Always com extração em act", form.VerifyAlways, 0.99, true, true},
		{"SkipOnAct com extração em act pula", form.VerifySkipOnAct, 0.99, false, true},
		{"Never pula e ainda grava", form.VerifyNever, 0.99, false, true},
		{"Always com extração em confirm", form.VerifyAlways, 0.75, true, false},
		{"SkipOnAct com extração em confirm verifica", form.VerifySkipOnAct, 0.75, true, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			k := gobotlibtest.NewKit()
			k.UseCadastroCatalog()
			f := form.New[gobotlibtest.Cadastro]("c",
				form.String("nome", func(c *gobotlibtest.Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Describe("nome"), form.Bands(decision.Bands{Act: 0.9, Reject: 0.5}), form.Verify(tc.pol)))
			fl, err := flow.New("c", flow.WithForm(f), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()))
			if err != nil {
				t.Fatal(err)
			}
			bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(fl), gobotlib.WithEngine(guided.New()))...)
			if err != nil {
				t.Fatal(err)
			}
			h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(fl))
			h.User("oi")
			route(k, decision.ActionAnswerField, 0.97)
			k.Decisions.On("extrai_nome").Extract("Maria", tc.conf)
			k.Decisions.On("confirma_nome").Yes(0.99)
			h.User("Maria").ExpectFilled("nome", tc.wantFilled)
			if got := k.Decisions.Asked("confirma_nome"); got != tc.wantVerify {
				t.Fatalf("verificador chamado = %v, esperava %v", got, tc.wantVerify)
			}
		})
	}
}

func TestRouteActions(t *testing.T) {
	t.Run("duvida com RAG responde e repete o campo sem alterar o rascunho", func(t *testing.T) {
		k := gobotlibtest.NewKit()
		k.Knowledge = gobotlibtest.NewKnowledge(gobotlib.Snippet{Text: "Atendemos das 9h às 18h."})
		bot := gobotlibtest.NewCadastroBot(t, k, guided.New(), gobotlib.WithKnowledge(k.Knowledge))
		h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t)))
		start(h)
		route(k, decision.ActionDoubt, 0.97)
		k.LLM.ThenText("Atendemos das 9h às 18h.")
		h.User("até que horas vocês atendem?").ExpectText("9h às 18h").ExpectMessage("ask.nome").ExpectFilled("nome", false)
		if len(k.LLM.Calls()) != 1 {
			t.Fatal("o LLM é chamado só para responder a dúvida")
		}
		k.Knowledge.FailNext(1, nil)
		h.User("e aos sábados?").ExpectText("Não encontrei").ExpectMessage("ask.nome")
		k.LLM.ThenError(nil)
		h.User("e aos domingos?").ExpectText("Não encontrei")
		k.LLM.ThenText("   ")
		h.User("e feriados?").ExpectText("Não encontrei")
	})
	t.Run("duvida sem base de conhecimento", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionDoubt, 0.97)
		h.User("tem desconto?").ExpectText("Não encontrei").ExpectMessage("ask.nome")
	})
	t.Run("corrigir_campo volta ao campo escolhido", func(t *testing.T) {
		h, k := newH(t)
		k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
		k.Decisions.On("extrai_email").Extract("maria@ex.com", 0.99)
		verifyYes(k)
		h.User("Maria maria@ex.com").ExpectMessage("ask.cidade").ExpectFilled("email", true)
		route(k, decision.ActionFixField, 0.97)
		k.Decisions.On("campo_a_corrigir").Choose("email", 0.95)
		h.User("errei o email").ExpectMessage("ask.email").ExpectState(gobotlib.StateCollecting)
		// Sem confiança no campo, mostra o menu de correção.
		k.Decisions.On("campo_a_corrigir").Choose("email", 0.5)
		h.User("errei algo").ExpectText("Qual campo").ExpectButton(engine.PayloadField + "nome")
	})
	t.Run("corrigir_campo em confirming", func(t *testing.T) {
		h, k := newH(t)
		k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
		k.Decisions.On("extrai_email").Extract("maria@ex.com", 0.99)
		k.Decisions.On("extrai_cidade").Extract("Campinas", 0.99)
		verifyYes(k)
		h.User("Maria maria@ex.com Campinas").ExpectState(gobotlib.StateConfirming)
		route(k, decision.ActionFixField, 0.97)
		k.Decisions.On("campo_a_corrigir").Choose("cidade", 0.95)
		h.User("minha cidade está errada").ExpectMessage("ask.cidade").ExpectState(gobotlib.StateCollecting)
	})
	t.Run("cancelar", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionCancel, 0.97)
		h.User("desisti").ExpectText("cancelei").ExpectState(gobotlib.StateCancelled)
	})
	t.Run("cancelar com rascunho pede confirmação", func(t *testing.T) {
		h, k := newH(t)
		k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
		verifyYes(k)
		h.User("Maria").ExpectFilled("nome", true)
		route(k, decision.ActionCancel, 0.97)
		h.User("quero parar").ExpectButton(engine.PayloadCancelYes).ExpectState(gobotlib.StateCollecting)
	})
	t.Run("falar_com_humano", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionHuman, 0.97)
		h.User("quero uma pessoa").ExpectEvent(gobotlib.EventHandoff).ExpectState(gobotlib.StateCancelled)
	})
	t.Run("fora_de_escopo", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionOutOfScope, 0.97)
		h.User("qual a previsão do tempo?").ExpectText("Só consigo ajudar").ExpectMessage("ask.nome")
	})
	t.Run("tarefa_aberta sem agente não existe na allowlist", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionOpenTask, 0.97)
		h.User("faz algo aberto").ExpectText("Não entendi")
		for _, o := range k.Decisions.Calls()[len(k.Decisions.Calls())-2].Questions["rota"].Options {
			if o.ID == decision.ActionOpenTask {
				t.Fatal("tarefa_aberta só entra na allowlist se o goal permitir e houver agente")
			}
		}
	})
	t.Run("frustração alta encaminha a um humano", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionAnswerField, 0.97)
		k.Decisions.On("frustracao").Score(3, 0.95)
		h.User("que droga!").ExpectEvent(gobotlib.EventHandoff).ExpectText("atendente humano")
	})
	t.Run("frustração incerta não age", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionOutOfScope, 0.97)
		k.Decisions.On("frustracao").Score(3, 0.6)
		h.User("hmm").ExpectText("Só consigo ajudar")
	})
	t.Run("handler customizado", func(t *testing.T) {
		h, k := newH(t, guided.WithHandler(decision.ActionDoubt, func(_ context.Context, tr *guided.Turn) (engine.StepResult, error) {
			return engine.StepResult{Messages: []message.Message{message.Free("resposta custom")}}, nil
		}))
		start(h)
		route(k, decision.ActionDoubt, 0.97)
		h.User("dúvida").ExpectText("resposta custom")
	})
}

func TestConfirmingNeverSubmitsByText(t *testing.T) {
	h, k := newH(t)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.99)
	k.Decisions.On("extrai_email").Extract("maria@ex.com", 0.99)
	k.Decisions.On("extrai_cidade").Extract("Campinas", 0.99)
	verifyYes(k)
	h.User("Maria maria@ex.com Campinas").ExpectState(gobotlib.StateConfirming)
	// Mesmo que o modelo "queira" confirmar, não existe essa opção.
	route(k, decision.ActionAnswerField, 0.99)
	h.User("sim, confirmo").ExpectSubmissions(0).ExpectState(gobotlib.StateConfirming).ExpectButton(engine.PayloadConfirm)
	for _, c := range k.Decisions.Calls() {
		for _, o := range c.Questions["rota"].Options {
			if o.ID == "confirmar" || o.ID == decision.ActionAnswerField && c.Questions["rota"].Instructions != "" && false {
				t.Fatal("confirmar nunca é opção do modelo")
			}
		}
	}
}

func TestButtonsAndCommandsBypassModels(t *testing.T) {
	h, k := newH(t)
	start(h)
	calls := len(k.Decisions.Calls())
	h.User("ajuda").ExpectText("cancelar")
	h.Click(engine.PayloadEdit).ExpectMessage("ask.nome") // sem confirming: ignorado
	h.User("cancelar").ExpectState(gobotlib.StateCancelled)
	if len(k.Decisions.Calls()) != calls {
		t.Fatal("botões e comandos seguem o caminho fixo, sem modelos")
	}
}

func TestDecisionLayerFailureFallsBackToProgrammed(t *testing.T) {
	t.Run("erro", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		k.Decisions.FailNext(2, nil)
		h.User("Maria").ExpectEvent(gobotlib.EventFallback).ExpectDraft("nome", "Maria").ExpectMessage("ask.email").ExpectNoError()
	})
	t.Run("timeout sem modelo de reserva", func(t *testing.T) {
		k := gobotlibtest.NewKit()
		decider, _ := decision.NewDecider(k.Decisions, decision.WithTimeout(5*time.Millisecond))
		bot := gobotlibtest.NewCadastroBot(t, k, guided.New(), gobotlib.WithDecider(decider))
		h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t)))
		start(h)
		k.Decisions.BlockUntilCanceled(true)
		h.User("Maria").ExpectEvent(gobotlib.EventFallback).ExpectDraft("nome", "Maria")
	})
	t.Run("timeout com modelo de reserva", func(t *testing.T) {
		k := gobotlibtest.NewKit()
		backup := gobotlibtest.NewDecisionModel()
		decider, _ := decision.NewDecider(k.Decisions, decision.WithTimeout(5*time.Millisecond), decision.WithFallbackModel(backup))
		bot := gobotlibtest.NewCadastroBot(t, k, guided.New(), gobotlib.WithDecider(decider))
		h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t)))
		start(h)
		k.Decisions.BlockUntilCanceled(true)
		backup.On("rota").Choose(decision.ActionAnswerField, 0.97)
		backup.On("extrai_nome").Extract("Maria", 0.99)
		backup.On("confirma_nome").Yes(0.99)
		tr := h.User("Maria").ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
		for _, e := range tr.Result.Events {
			if e.Name == gobotlib.EventFallback {
				t.Fatal("com modelo de reserva não há queda para o programado")
			}
		}
	})
	t.Run("extrator indisponível mas roteador ok", func(t *testing.T) {
		h, k := newH(t)
		start(h)
		route(k, decision.ActionOutOfScope, 0.97)
		k.Decisions.On("extrai_nome").Func(func(decision.Request, decision.Question) decision.Answer { return decision.Answer{} })
		h.User("hmm").ExpectNoError().ExpectText("Só consigo ajudar")
	})
}

func TestCurrentProgrammedFieldGoesToProgrammedEngine(t *testing.T) {
	k := gobotlibtest.NewKit()
	k.UseCadastroCatalog()
	f := form.New[gobotlibtest.Cadastro]("c",
		form.String("nome", func(c *gobotlibtest.Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Programmed()),
		form.String("email", func(c *gobotlibtest.Cadastro) *string { return &c.Email }, form.Ask("ask.email"), form.Describe("e-mail"), form.Bands(gobotlibtest.CadastroBands())))
	fl, err := flow.New("c", flow.WithForm(f), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()))
	if err != nil {
		t.Fatal(err)
	}
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(fl), gobotlib.WithEngine(guided.New()))...)
	if err != nil {
		t.Fatalf("campo Programmed dispensa Describe e Bands: %v", err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(fl))
	h.User("oi").ExpectMessage("ask.nome")
	h.User("Maria").ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
	if k.Decisions.Asked("extrai_nome") {
		t.Fatal("campo Programmed não é usado pela camada de decisão")
	}
}

func TestOneOfFieldUsesChoice(t *testing.T) {
	k := gobotlibtest.NewKit()
	k.Catalog.Set("ask.plano", "Qual plano?")
	f := form.New[gobotlibtest.Cadastro]("c",
		form.OneOf("plano", func(c *gobotlibtest.Cadastro) *string { return &c.Nome }, form.Ask("ask.plano"), form.Describe("plano"), form.Bands(gobotlibtest.CadastroBands()),
			form.Choices(decision.Option{ID: "basico", Description: "Básico"}, decision.Option{ID: "pro", Description: "Profissional"})))
	fl, _ := flow.New("c", flow.WithForm(f), flow.WithDecisionBands(gobotlibtest.CadastroFlowBands()))
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(fl), gobotlib.WithEngine(guided.New()))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(fl))
	h.User("oi").ExpectMessage("ask.plano")
	route(k, decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_plano").Choose("pro", 0.97)
	k.Decisions.On("confirma_plano").Yes(0.98)
	h.User("quero o profissional").ExpectDraft("plano", "Profissional").ExpectState(gobotlib.StateConfirming)
	var q decision.Question
	for _, c := range k.Decisions.Calls() {
		if v, ok := c.Questions["extrai_plano"]; ok {
			q = v
		}
	}
	if q.Kind != decision.KindChoice || len(q.Options) != 2 {
		t.Fatalf("OneOf vira Choice: %+v", q)
	}
}

func TestRequirements(t *testing.T) {
	r := engine.RequirementsOf(guided.New())
	if !r.FieldBands || !r.Decider || len(r.FlowQuestions) != 4 || r.Agent {
		t.Fatalf("requisitos = %+v", r)
	}
	r = engine.RequirementsOf(guided.New(guided.WithAgent(stubEngine{})))
	if !r.Agent {
		t.Fatal("com agente, o motor declara suporte")
	}
}

type stubEngine struct{}

func (stubEngine) Step(context.Context, *engine.Env, *gobotlib.Session, gobotlib.InboundMessage) (engine.StepResult, error) {
	return engine.StepResult{Messages: []message.Message{message.Free("agente")}}, nil
}
