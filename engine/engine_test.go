package engine_test

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/message"
)

func TestCommand(t *testing.T) {
	tests := map[string]string{
		"cancelar": engine.CmdCancel, " CANCELA ": engine.CmdCancel, "cancel": engine.CmdCancel,
		"ajuda": engine.CmdHelp, "Help": engine.CmdHelp,
		"humano": engine.CmdHuman, "atendente": engine.CmdHuman, "falar com humano": engine.CmdHuman,
		"": "", "quero cancelar o pedido": "", "oi": "",
	}
	for in, want := range tests {
		if got := engine.Command(in); got != want {
			t.Errorf("Command(%q) = %q, esperava %q", in, got, want)
		}
	}
}

func TestRequirementsMerge(t *testing.T) {
	a := engine.Requirements{FieldBands: true, FlowQuestions: []string{"a", "b"}}
	b := engine.Requirements{Decider: true, LLM: true, Agent: true, FlowQuestions: []string{"b", "c"}}
	got := a.Merge(b)
	if !got.FieldBands || !got.Decider || !got.LLM || !got.Agent || !slices.Equal(got.FlowQuestions, []string{"a", "b", "c"}) {
		t.Fatalf("merge = %+v", got)
	}
	if r := engine.RequirementsOf(programmed.New()); r.Decider {
		t.Fatalf("o motor sem RequirementsProvider não exige nada: %+v", r)
	}
}

// Os passos compartilhados (Prompt, Advance, HandleButton, EditMenu, GoToField,
// AskValueConfirmation, Fail, Handoff, DoCancel…) são exercitados por uma
// conversa completa pelo motor programado.
func TestSharedStepsThroughAFullConversation(t *testing.T) {
	h, k, _ := gobotlibtest.NewCadastroHarness(t, programmed.New())
	h.User("oi").ExpectMessage("ask.nome")
	h.User("Maria").ExpectMessage("ask.email")
	h.User("x").ExpectText("e-mail não parece válido")
	h.User("m@ex.com")
	h.User("Campinas").ExpectState(gobotlib.StateConfirming).ExpectButton(engine.PayloadConfirm)
	h.Click(engine.PayloadEdit).ExpectButton(engine.PayloadField + "cidade")
	h.Click(engine.PayloadField + "cidade").ExpectMessage("ask.cidade")
	h.User("Santos").ExpectDraft("cidade", "Santos").ExpectState(gobotlib.StateConfirming)
	h.Click(engine.PayloadCancel).ExpectButton(engine.PayloadCancelYes)
	h.Click(engine.PayloadCancelYes).ExpectState(gobotlib.StateCancelled).ExpectEvent(gobotlib.EventCancelled)
	h.User("oi").ExpectMessage("ask.nome")
	h.User("humano").ExpectEvent(gobotlib.EventHandoff)
	if k.Sink.Calls() != 0 {
		t.Fatal("nada foi enviado ao sink")
	}
}

// shoutRewriter reescreve tudo o que lhe pedem, para provar que as mensagens
// Locked e Fixed nunca passam por ele.
type shoutRewriter struct {
	mu   sync.Mutex
	seen []string
}

func (r *shoutRewriter) Rewrite(_ context.Context, m message.Message, fixed string) (string, bool) {
	r.mu.Lock()
	r.seen = append(r.seen, m.Key)
	r.mu.Unlock()
	return strings.ToUpper(fixed), true
}

func TestLockedMessagesAreNeverRewrittenByTheBot(t *testing.T) {
	k := gobotlibtest.NewKit()
	rw := &shoutRewriter{}
	k.Catalog = message.NewCatalog(message.WithRewriter(rw))
	k.UseCadastroCatalog()
	k.Catalog.Set("tailored.demo", "mensagem adaptável")
	bot, err := gobotlib.New(k.Sessions, append(k.Options(), gobotlib.WithFlows(gobotlibtest.CadastroFlow(t)), gobotlib.WithCatalog(k.Catalog))...)
	if err != nil {
		t.Fatal(err)
	}
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(gobotlibtest.CadastroFlow(t)))
	h.User("oi").ExpectText("Qual é o seu nome?") // Fixed: intacta
	h.User("Maria")
	h.User("m@ex.com")
	sum := h.User("Campinas").ExpectState(gobotlib.StateConfirming)
	sum.ExpectText("Nome: Maria").ExpectText("E-mail: m@ex.com").ExpectText("Cidade: Campinas") // Locked: byte a byte
	for _, key := range rw.seen {
		if key == "confirm.summary" || key == "ask.nome" {
			t.Fatalf("o Rewriter viu a mensagem %q, que nunca pode ser reescrita", key)
		}
	}
	// Controle: uma mensagem Tailored realmente passa pelo Rewriter (o teste acima não é vácuo).
	got, err := k.Catalog.Render(context.Background(), message.Message{Key: "tailored.demo", Mode: message.Tailored})
	if err != nil || got.Plain() != "MENSAGEM ADAPTÁVEL" {
		t.Fatalf("Tailored deveria ser reescrita: %v %v", got, err)
	}
	h.Click(engine.PayloadConfirm).ExpectText("registrados") // Locked: não virou maiúsculas
}

func TestSharedStepsWithDecisionLayer(t *testing.T) {
	h, k, _ := gobotlibtest.NewCadastroHarness(t, guided.New())
	h.User("oi").ExpectMessage("ask.nome")
	k.Decisions.On("rota").Choose(decision.ActionAnswerField, 0.97)
	k.Decisions.On("extrai_nome").Extract("Maria", 0.75)
	k.Decisions.On("confirma_nome").Yes(0.97)
	h.User("Maria").ExpectButton(engine.PayloadValueYes)
	h.Click(engine.PayloadValueYes).ExpectDraft("nome", "Maria")
	// Histórico e rascunho vão ao modelo; o valor final nunca é escrito por ele.
	k.Decisions.On("extrai_email").Extract("m@ex.com", 0.97)
	k.Decisions.On("confirma_email").Yes(0.97)
	h.User("m@ex.com")
	var st decision.State
	for _, c := range k.Decisions.Calls() {
		if _, ok := c.Questions["extrai_email"]; ok {
			st = c.State
		}
	}
	if st.Form == nil || st.Form.Filled["nome"] != "Maria" || len(st.History) == 0 || st.Message != "m@ex.com" {
		t.Fatalf("estado enviado ao modelo = %+v", st)
	}
	// Valor rejeitado pela faixa pede o campo de novo (Retry).
	k.Decisions.On("extrai_cidade").Extract("Campinas", 0.2)
	h.User("Campinas").ExpectFilled("cidade", false).ExpectMessage("ask.cidade")
}

func TestVerifyDirectly(t *testing.T) {
	k := gobotlibtest.NewKit()
	f := gobotlibtest.CadastroForm()
	nome, _ := f.Field("nome")
	cidade, _ := f.Field("cidade")
	cands := []engine.Candidate{
		{Field: nome, Value: "Maria", Band: decision.BandAct},
		{Field: cidade, Value: "Campinas", Band: decision.BandAct},
	}
	env := &engine.Env{Decider: k.Decider, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	// Sem regras: o fake recusa → o candidato verificado cai para BandReject; SkipOnAct em Act é pulado.
	out := engine.Verify(t.Context(), env, decision.State{}, cands)
	if out[0].Band != decision.BandReject || out[1].Band != decision.BandAct {
		t.Fatalf("faixas = %v %v", out[0].Band, out[1].Band)
	}
	if got := engine.Verify(t.Context(), &engine.Env{}, decision.State{}, cands); got[0].Band != decision.BandAct {
		t.Fatal("sem Decider não há verificação")
	}
}
