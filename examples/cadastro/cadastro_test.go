package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/engine/hybrid"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/gobotlibtest"
)

func TestProgrammedTerminalSession(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot, err := NewBot(k, nil)
	if err != nil {
		t.Fatal(err)
	}
	in := strings.NewReader("oi\nMaria Silva\nmaria@ex.com\n529.982.247-25\nCampinas\n1\n")
	var out bytes.Buffer
	if err := Run(context.Background(), bot, in, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"nome completo", "[1] Confirmar", "[cadastro enviado: Maria Silva <maria@ex.com> — Campinas]"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("saída sem %q:\n%s", want, out.String())
		}
	}
	if got := k.Sink.Submissions(); len(got) != 1 || got[0].Form.(Cadastro).CPF != "52998224725" {
		t.Fatalf("submissões = %+v", got)
	}
}

func TestSensitiveFieldNeverReachesModels(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot, err := NewBot(k, guided.New())
	if err != nil {
		t.Fatalf("o campo Programmed dispensa Describe e Bands: %v", err)
	}
	fl, _ := Flow()
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(fl))
	h.User("oi")
	k.Decisions.On("rota").Choose(decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_nome").Extract("Maria Silva", 0.97)
	k.Decisions.On("confirma_nome").Yes(0.97)
	h.User("Maria Silva").ExpectDraft("nome", "Maria Silva")
	k.Decisions.On("extrai_email").Extract("maria@ex.com", 0.97)
	k.Decisions.On("confirma_email").Yes(0.97)
	h.User("maria@ex.com")
	for _, c := range k.Decisions.Calls() {
		if _, ok := c.Questions["extrai_cpf"]; ok {
			t.Fatal("o CPF não pode ser perguntado à camada de decisão")
		}
	}
}

func TestSameFlowWithHybridEngine(t *testing.T) {
	k := gobotlibtest.NewKit()
	eng := hybrid.New(programmed.New(), guided.New(), hybrid.WithPolicy(hybrid.PerField()))
	bot, err := NewBot(k, eng)
	if err != nil {
		t.Fatal(err)
	}
	fl, _ := Flow()
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(fl))
	h.User("oi").ExpectMessage("ask.nome")
	h.User("Maria Silva").ExpectDraft("nome", "Maria Silva").ExpectMessage("ask.email")
	h.User("maria@ex.com").ExpectMessage("ask.cpf")
	h.User("111.111.111-11").ExpectFilled("cpf", false).ExpectText("CPF não parece válido")
	h.User("52998224725").ExpectMessage("ask.cidade")
	h.User("Campinas").ExpectState(gobotlib.StateConfirming).ExpectButton(engine.PayloadConfirm)
	h.Confirm().ExpectSubmissions(1)
	if len(k.Decisions.Calls()) != 0 {
		t.Fatal("sem campos interpretados, o híbrido por campo nunca chama modelos")
	}
}

func TestFlowAndCatalogAreValid(t *testing.T) {
	if _, err := Flow(); err != nil {
		t.Fatal(err)
	}
	if errs := Definition().Validate(); errs != nil {
		t.Fatalf("definição inválida: %v", errs)
	}
}
