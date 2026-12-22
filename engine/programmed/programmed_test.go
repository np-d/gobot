package programmed_test

import (
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/gobotlibtest"
)

func newH(t *testing.T) (*gobotlibtest.Harness, *gobotlibtest.Kit) {
	t.Helper()
	h, k, _ := gobotlibtest.NewCadastroHarness(t, programmed.New())
	return h, k
}

func TestRequirementsAreEmpty(t *testing.T) {
	r := engine.RequirementsOf(programmed.New())
	if r.FieldBands || r.Decider || r.LLM || r.Agent || len(r.FlowQuestions) != 0 {
		t.Fatalf("o motor programado não exige nada: %+v", r)
	}
}

func TestHappyPathAndValidation(t *testing.T) {
	h, _ := newH(t)
	h.User("oi").ExpectMessage("ask.nome")
	h.User("Maria").ExpectMessage("ask.email").ExpectEvent(gobotlib.EventFieldAccepted)
	h.User("errado").ExpectEvent(gobotlib.EventFieldRejected).ExpectMessage("ask.email")
	h.User("m@ex.com")
	h.User("Campinas").ExpectState(gobotlib.StateConfirming)
	h.Confirm().ExpectSubmissions(1)
}

func TestEmptyAndMediaMessages(t *testing.T) {
	h, _ := newH(t)
	h.User("oi")
	h.User("   ").ExpectMessage("ask.nome").ExpectFilled("nome", false)
	h.Send(gobotlib.Unsupported{Detail: "sticker"}).ExpectMessage("ask.nome")
}

func TestPendingValueConfirmation(t *testing.T) {
	// Um valor pendente (faixa BandConfirm de quem chamou CollectValue) é confirmado por botão ou texto.
	h, k := newH(t)
	h.User("oi")
	s, _, _ := k.Sessions.Get(t.Context(), h.ConversationKey())
	s.PendingValue = &gobotlib.PendingValue{Field: "nome", Value: "Maria"}
	if err := k.Sessions.Save(t.Context(), &s, 1<<40); err != nil {
		t.Fatal(err)
	}
	h.Click(engine.PayloadValueYes).ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
}

func TestEditMenuGoToFieldAndInvalidField(t *testing.T) {
	h, _ := newH(t)
	h.User("oi")
	h.User("Maria")
	h.User("m@ex.com")
	h.User("Campinas")
	h.Click(engine.PayloadEdit).ExpectButton(engine.PayloadField + "nome")
	h.Click(engine.PayloadField + "inexistente").ExpectNoError()
	h.Click(engine.PayloadField + "nome").ExpectMessage("ask.nome")
	h.User("Joana").ExpectState(gobotlib.StateConfirming).ExpectDraft("nome", "Joana")
}

func TestCancelAndHelpCommands(t *testing.T) {
	h, _ := newH(t)
	h.User("oi")
	h.User("Maria")
	h.User("ajuda").ExpectText("cancelar")
	h.User("cancelar").ExpectButton(engine.PayloadCancelYes)
	h.User("não").ExpectState(gobotlib.StateCollecting)
	h.User("cancelar")
	h.User("sim").ExpectState(gobotlib.StateCancelled)
}

func TestPendingValueAnsweredByText(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		filled      bool
	}{{"sim", "sim", true}, {"não", "não", false}, {"outra resposta vira nova resposta", "Joana", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h, k := newH(t)
			h.User("oi")
			s, _, _ := k.Sessions.Get(t.Context(), h.ConversationKey())
			s.PendingValue = &gobotlib.PendingValue{Field: "nome", Value: "Maria"}
			if err := k.Sessions.Save(t.Context(), &s, 1<<40); err != nil {
				t.Fatal(err)
			}
			h.User(tc.reply).ExpectFilled("nome", tc.filled)
		})
	}
}

func TestCancelConfirmationReaskedOnUnclearAnswer(t *testing.T) {
	h, _ := newH(t)
	h.User("oi")
	h.User("Maria")
	h.User("cancelar").ExpectButton(engine.PayloadCancelYes)
	h.User("confirmo").ExpectButton(engine.PayloadCancelYes).ExpectState(gobotlib.StateCollecting)
	h.User("talvez").ExpectButton(engine.PayloadCancelNo)
}

func TestConfirmingTextNeverSubmitsAndHumanHandoff(t *testing.T) {
	h, _ := newH(t)
	h.User("oi")
	h.User("Maria")
	h.User("m@ex.com")
	h.User("Campinas")
	h.User("sim").ExpectText("Use os botões").ExpectSubmissions(0)
	h.User("humano").ExpectEvent(gobotlib.EventHandoff)
}

func TestClosedSessionPrompt(t *testing.T) {
	h, k := newH(t)
	h.User("oi")
	h.User("cancelar").ExpectState(gobotlib.StateCancelled)
	s, _, _ := k.Sessions.Get(t.Context(), h.ConversationKey())
	if s.Active() {
		t.Fatal("sessão cancelada não está ativa")
	}
}
