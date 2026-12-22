package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/agent"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

func newH(t *testing.T, opts ...agent.Option) (*gobotlibtest.Harness, *gobotlibtest.Kit) {
	t.Helper()
	h, k, _ := gobotlibtest.NewCadastroHarness(t, agent.New(opts...))
	return h, k
}

func verifyYes(k *gobotlibtest.Kit) {
	for _, f := range []string{"nome", "email", "cidade"} {
		k.Decisions.On("confirma_" + f).Yes(0.97)
	}
}

func TestReplyAndSetFields(t *testing.T) {
	h, k := newH(t)
	verifyYes(k)
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria Silva"}}`).ThenTool("reply", `{"text":"Prazer, Maria! Qual o seu e-mail?"}`)
	h.User("Sou a Maria Silva").ExpectText("Prazer, Maria").ExpectDraft("nome", "Maria Silva").ExpectFilled("nome", true)
	// Texto livre do modelo encerra o turno.
	k.LLM.ThenText("Pode me passar o e-mail?")
	h.User("ok").ExpectText("e-mail?").ExpectReplies(1)
	if k.LLM.Remaining() != 0 {
		t.Fatal("roteiro deveria ter sido consumido")
	}
}

func TestSetFieldsGuardrails(t *testing.T) {
	tests := []struct {
		name   string
		args   string
		msg    string
		filled bool
		setup  func(k *gobotlibtest.Kit)
	}{
		{"valor inválido pelo validador", `{"fields":{"email":"naoéemail"}}`, "naoéemail", false, verifyYes},
		{"valor que não aparece na mensagem", `{"fields":{"nome":"Carlos"}}`, "Maria", false, verifyYes},
		{"campo inexistente", `{"fields":{"cpf":"123"}}`, "123", false, verifyYes},
		{"verificador diz não", `{"fields":{"nome":"Maria"}}`, "Maria", false, func(k *gobotlibtest.Kit) { k.Decisions.On("confirma_nome").No(0.95) }},
		{"verificador recusa", `{"fields":{"nome":"Maria"}}`, "Maria", false, func(k *gobotlibtest.Kit) { k.Decisions.On("confirma_nome").Refuse() }},
		{"verificador indisponível", `{"fields":{"nome":"Maria"}}`, "Maria", false, func(k *gobotlibtest.Kit) { k.Decisions.FailNext(5, nil) }},
		{"valor verificado entra", `{"fields":{"nome":"Maria"}}`, "Maria", true, verifyYes},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, k := newH(t)
			tc.setup(k)
			k.LLM.ThenTool("set_fields", tc.args).ThenText("ok")
			h.User(tc.msg).ExpectFilled("nome", tc.filled)
			calls := k.LLM.Calls()
			if len(calls) != 2 {
				t.Fatalf("chamadas ao LLM = %d", len(calls))
			}
			last := calls[1].Messages[len(calls[1].Messages)-1]
			if last.Role != llm.RoleTool || last.Content == "" {
				t.Fatalf("o resultado da ferramenta deve voltar ao modelo: %+v", last)
			}
		})
	}
}

func TestSkipOnActIsAlwaysVerifiedInAgent(t *testing.T) {
	h, k := newH(t)
	k.Decisions.On("confirma_cidade").No(0.95)
	k.LLM.ThenTool("set_fields", `{"fields":{"cidade":"Campinas"}}`).ThenText("ok")
	h.User("Campinas").ExpectFilled("cidade", false)
	if !k.Decisions.Asked("confirma_cidade") {
		t.Fatal("o agente não tem faixa de extração para pular: verifica sempre")
	}
}

func TestAgentWithoutDeciderSkipsVerification(t *testing.T) {
	k := gobotlibtest.NewKit()
	bot := gobotlibtest.NewCadastroBot(t, k, agent.New(), gobotlib.WithDecider(nil))
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t)))
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria"}}`).ThenText("ok")
	h.User("Maria").ExpectFilled("nome", true)
}

func TestFullFlowToSubmitOnlyByButton(t *testing.T) {
	h, k := newH(t)
	verifyYes(k)
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria","email":"maria@ex.com","cidade":"Campinas"}}`).ThenTool("request_confirmation", `{}`)
	h.User("Maria, maria@ex.com, Campinas").ExpectState(gobotlib.StateConfirming).ExpectButton(engine.PayloadConfirm).ExpectSubmissions(0)
	// "confirmo" em texto não envia: sequer chega ao agente com poder de submit.
	k.LLM.ThenText("Use os botões abaixo, por favor.")
	h.User("confirmo").ExpectSubmissions(0).ExpectState(gobotlib.StateConfirming)
	h.Confirm().ExpectSubmissions(1).ExpectState(gobotlib.StateCompleted)
}

func TestRequestConfirmationWithMissingFieldsFails(t *testing.T) {
	h, k := newH(t)
	k.LLM.ThenTool("request_confirmation", `{}`).ThenText("Faltam campos; qual o seu nome?")
	h.User("pronto").ExpectState(gobotlib.StateCollecting).ExpectText("qual o seu nome").ExpectSubmissions(0)
}

func TestClearFieldAndCancelAndHandoff(t *testing.T) {
	h, k := newH(t)
	verifyYes(k)
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria"}}`).ThenTool("clear_field", `{"name":"nome"}`).ThenText("Apaguei.")
	h.User("Maria").ExpectFilled("nome", false)
	k.LLM.ThenTool("cancel", `{}`)
	h.User("deixa").ExpectState(gobotlib.StateCancelled).ExpectText("cancelei")
	h2, k2 := newH(t)
	k2.LLM.ThenTool("handoff_human", `{}`)
	h2.User("quero gente").ExpectEvent(gobotlib.EventHandoff).ExpectState(gobotlib.StateCancelled)
}

func TestSendMessageValidatesCatalogKey(t *testing.T) {
	h, k := newH(t)
	k.LLM.ThenTool("send_message", `{"key":"nao.existe"}`).ThenTool("send_message", `{"key":"ask.nome"}`)
	h.User("oi").ExpectMessage("ask.nome").ExpectReplies(1)
}

func TestReservedToolNamesAndCustomTools(t *testing.T) {
	if len(agent.ReservedToolNames()) < 8 {
		t.Fatalf("reservados = %v", agent.ReservedToolNames())
	}
	h, k := newH(t, agent.WithTools(echoTool{}))
	k.LLM.ThenTool("echo", `{"x":"1"}`).ThenText("feito")
	h.User("oi").ExpectText("feito")
	if got := k.LLM.Calls()[1].Messages; got[len(got)-1].Content != "eco:1" {
		t.Fatalf("resultado da ferramenta = %+v", got[len(got)-1])
	}
	// Argumentos inválidos pelo schema nunca executam a ferramenta.
	k.LLM.ThenTool("echo", `{"y":1}`).ThenText("ok")
	h.User("de novo")
}

type echoTool struct{}

func (echoTool) Spec() tool.Spec {
	return tool.Spec{Name: "echo", Description: "eco", Schema: []byte(`{"type":"object","required":["x"],"properties":{"x":{"type":"string"}}}`)}
}
func (echoTool) Execute(_ context.Context, _ tool.Context, c tool.Call) (tool.Result, error) {
	var a struct{ X string }
	_ = json.Unmarshal(c.Args, &a)
	return tool.Result{Content: "eco:" + a.X}, nil
}

func TestMaxStepsForcesReplyThenFailure(t *testing.T) {
	h, k := newH(t, agent.WithMaxSteps(2))
	k.LLM.ThenTool("echoless", `{}`).ThenTool("echoless", `{}`)
	tr := h.User("oi").ExpectEvent(gobotlib.EventFallback).ExpectMessage("ask.nome")
	_ = tr
	calls := k.LLM.Calls()
	if len(calls) != 2 || calls[0].ToolChoice != "" || calls[1].ToolChoice != "reply" {
		t.Fatalf("tool_choice forçado na última etapa: %+v", calls)
	}
}

func TestLLMFailureLockOutAndReset(t *testing.T) {
	h, k, _ := gobotlibtest.NewCadastroHarness(t, agent.New(), gobotlib.WithLLMFailureLimit(2))
	verifyYes(k)
	// Falhas não consecutivas não travam: um sucesso zera o contador.
	k.LLM.ThenError(nil).ThenText("tudo bem")
	h.User("a").ExpectEvent(gobotlib.EventFallback).ExpectMessage("ask.nome")
	h.User("b").ExpectText("tudo bem")
	k.LLM.ThenError(nil)
	h.User("c").ExpectEvent(gobotlib.EventFallback)
	if k.LLM.Remaining() != 0 {
		t.Fatal("o LLM deveria ter sido chamado")
	}
	// Segunda falha consecutiva: trava no programado.
	k.LLM.ThenError(nil)
	h.User("d").ExpectEvent(gobotlib.EventLLMLockedOut)
	// Travada: o agente nem chama o LLM; o texto vai ao programado.
	before := len(k.LLM.Calls())
	h.User("Maria Silva").ExpectEvent(gobotlib.EventFieldAccepted).ExpectMessage("ask.email")
	if len(k.LLM.Calls()) != before {
		t.Fatal("conversa travada não chama o LLM")
	}
}

func TestDeferredReply(t *testing.T) {
	type rec struct{ reasons []agent.EndReason }
	t.Run("ReplyAlways roda em todo turno e pode substituir", func(t *testing.T) {
		r := &rec{}
		h, k := newH(t, agent.WithDeferredReply(agent.ReplyAlways(func(_ context.Context, o agent.TurnOutcome) ([]message.Message, error) {
			r.reasons = append(r.reasons, o.Reason)
			return append(o.Replies, message.Free("(rodapé)")), nil
		})))
		k.LLM.ThenText("olá").ThenTool("reply", `{"text":"oi"}`).ThenError(nil)
		h.User("1").ExpectText("olá").ExpectText("(rodapé)")
		h.User("2").ExpectText("oi").ExpectText("(rodapé)")
		h.User("3").ExpectText("(rodapé)")
		want := []agent.EndReason{agent.EndText, agent.EndTerminalTool, agent.EndError}
		if len(r.reasons) != 3 || r.reasons[0] != want[0] || r.reasons[1] != want[1] || r.reasons[2] != want[2] {
			t.Fatalf("motivos = %v", r.reasons)
		}
	})
	t.Run("ReplyIfMissing só age sem resposta", func(t *testing.T) {
		calls := 0
		h, k := newH(t, agent.WithDeferredReply(agent.ReplyIfMissing(func(_ context.Context, o agent.TurnOutcome) ([]message.Message, error) {
			calls++
			return []message.Message{message.Free("resposta adiada")}, nil
		})))
		k.LLM.ThenText("direto").ThenError(nil)
		h.User("1").ExpectText("direto")
		h.User("2").ExpectText("resposta adiada")
		if calls != 1 {
			t.Fatalf("chamadas = %d", calls)
		}
	})
	t.Run("erro do gancho mantém as respostas do modelo", func(t *testing.T) {
		h, k := newH(t, agent.WithDeferredReply(func(context.Context, agent.TurnOutcome) ([]message.Message, error) {
			return nil, errors.New("falhou")
		}))
		k.LLM.ThenText("do modelo")
		h.User("1").ExpectText("do modelo")
	})
	t.Run("sem gancho e sem resposta, o campo atual é perguntado", func(t *testing.T) {
		h, k := newH(t)
		k.LLM.ThenTurn(llm.ModelTurn{})
		h.User("1").ExpectMessage("ask.nome").ExpectEvent(gobotlib.EventFallback)
	})
	t.Run("o gancho recebe a sessão", func(t *testing.T) {
		var got *gobotlib.Session
		h, k := newH(t, agent.WithDeferredReply(agent.ReplyAlways(func(_ context.Context, o agent.TurnOutcome) ([]message.Message, error) {
			got = o.Session
			return o.Replies, nil
		})))
		k.LLM.ThenText("oi")
		h.User("1")
		if got == nil || !got.Started {
			t.Fatalf("session = %+v", got)
		}
	})
}

func TestEndReasonString(t *testing.T) {
	for r, s := range map[agent.EndReason]string{agent.EndText: "text", agent.EndTerminalTool: "terminal_tool", agent.EndMaxSteps: "max_steps", agent.EndError: "error", agent.EndFallback: "fallback"} {
		if r.String() != s {
			t.Fatalf("%d → %q", r, r.String())
		}
	}
}

func TestFixedCommandsAndYesNoBypassLLM(t *testing.T) {
	h, k := newH(t)
	verifyYes(k)
	k.LLM.ThenTool("set_fields", `{"fields":{"nome":"Maria"}}`).ThenText("ok")
	h.User("Maria")
	n := len(k.LLM.Calls())
	h.User("humano").ExpectEvent(gobotlib.EventHandoff)
	h2, k2 := newH(t)
	h2.User("cancelar").ExpectState(gobotlib.StateCancelled)
	if len(k2.LLM.Calls()) != 0 || len(k.LLM.Calls()) != n {
		t.Fatal("comandos fixos não chamam o LLM")
	}
}
