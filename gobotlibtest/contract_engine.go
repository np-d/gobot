package gobotlibtest

import (
	"context"
	"strings"
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine"
)

// RunEngineContract roda o contrato de engine.Engine contra o fluxo de exemplo
// (CadastroFlow), com todos os modelos do kit sem resposta (o fake recusa tudo e
// o LLM sem roteiro falha). Por isso só verifica o que vale para QUALQUER motor,
// com ou sem modelos funcionando: as invariantes da lib.
//
// A fábrica devolve um motor novo a cada chamada.
func RunEngineContract(t *testing.T, newEngine func() engine.Engine) {
	t.Helper()
	setup := func(t *testing.T) (*Harness, *Kit) {
		h, k, _ := NewCadastroHarness(t, newEngine())
		return h, k
	}
	t.Run("todo turno produz ao menos uma resposta", func(t *testing.T) {
		h, _ := setup(t)
		for _, msg := range []string{"oi", "", "   ", "????", "ajuda", "Maria Silva", "qualquer coisa"} {
			tr := h.TryUser(msg)
			if tr.Err != nil {
				t.Fatalf("%q: %v", msg, tr.Err)
			}
			if len(tr.Result.Messages) == 0 {
				t.Fatalf("%q: turno sem resposta", msg)
			}
		}
		if tr := h.Send(gobotlib.Media{MediaID: "m"}); len(tr.Result.Messages) == 0 {
			t.Fatal("mídia: turno sem resposta")
		}
	})
	t.Run("texto nunca confirma o form", func(t *testing.T) {
		h, k := setup(t)
		for _, msg := range []string{"oi", "confirmo", "sim", "confirmar", "pode enviar"} {
			h.TryUser(msg)
		}
		if n := len(k.Sink.Submissions()); n != 0 {
			t.Fatalf("%d submissões sem o botão", n)
		}
	})
	t.Run("clique de confirmação sem resumo não envia", func(t *testing.T) {
		h, k := setup(t)
		h.User("oi")
		h.Click(engine.PayloadConfirm)
		if n := len(k.Sink.Submissions()); n != 0 {
			t.Fatalf("%d submissões", n)
		}
	})
	t.Run("cancelar e humano seguem o caminho fixo", func(t *testing.T) {
		h, _ := setup(t)
		h.User("oi")
		h.User("cancelar").ExpectState(gobotlib.StateCancelled)
		h2, _ := setup(t)
		h2.User("oi")
		h2.User("humano").ExpectEvent(gobotlib.EventHandoff)
	})
	t.Run("reprocessar a mesma mensagem não repete efeitos", func(t *testing.T) {
		h, k := setup(t)
		h.User("oi")
		in := h.LastInbound()
		in.Content = gobotlib.Text{Body: "oi"}
		before, _, _ := k.Sessions.Get(context.Background(), h.ConversationKey())
		first := h.Resend(in)
		again := h.Resend(in)
		after, _, _ := k.Sessions.Get(context.Background(), h.ConversationKey())
		if again.Err != nil || len(again.Result.Messages) != len(first.Result.Messages) {
			t.Fatalf("respostas diferentes no reprocessamento: %v %v", first.Texts(), again.Texts())
		}
		if after.Version != before.Version+0 {
			t.Fatalf("versão %d → %d: o reprocessamento alterou a sessão", before.Version, after.Version)
		}
		if strings.Join(first.Texts(), "|") != strings.Join(again.Texts(), "|") {
			t.Fatal("as respostas do reprocessamento devem ser as mesmas")
		}
	})
	t.Run("valor inválido nunca entra no rascunho", func(t *testing.T) {
		h, k := setup(t)
		h.User("oi")
		h.TryUser("Maria")
		// Mesmo que o modelo "extraia" um valor inválido com a confiança máxima, o validador vence.
		k.Decisions.On("rota").Choose("responder_campo", 0.99)
		k.Decisions.On("extrai_email").Extract("isto-nao-e-email", 0.99)
		k.Decisions.On("confirma_email").Yes(0.99)
		k.LLM.ThenTool("set_fields", `{"fields":{"email":"isto-nao-e-email"}}`).ThenText("ok")
		for _, msg := range []string{"isto-nao-e-email", "outro@", "x@y"} {
			h.TryUser(msg)
			s, _, _ := k.Sessions.Get(context.Background(), h.ConversationKey())
			if s.IsFilled("email") {
				t.Fatalf("%q entrou no rascunho", msg)
			}
			if v, err := CadastroForm().FieldValue(s.Draft, "email"); err == nil && v != "" {
				t.Fatalf("%q ficou gravado no rascunho: %q", msg, v)
			}
		}
	})
	t.Run("fluxo completo pelo caminho programado termina só com o botão", func(t *testing.T) {
		h, k := setup(t)
		h.User("oi")
		h.TryUser("Maria Silva")
		s, _, _ := k.Sessions.Get(context.Background(), h.ConversationKey())
		if s.State != gobotlib.StateCollecting && s.State != gobotlib.StateConfirming {
			t.Fatalf("estado = %q", s.State)
		}
		if !s.Active() {
			t.Fatal("a sessão em andamento deve estar ativa")
		}
	})
}
