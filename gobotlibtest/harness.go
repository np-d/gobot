package gobotlibtest

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/runtime"
)

// Harness permite à aplicação testar os próprios fluxos sem infraestrutura:
// conversa roteirizada contra um Bot montado com fakes (seção 16.4).
type Harness struct {
	t     *testing.T
	bot   *gobotlib.Bot
	kit   *Kit
	flows []flow.Flow
	seq   int
	proc  *runtime.Processor
	user  gobotlib.Participant
}

// HarnessOption configura o Harness.
type HarnessOption func(*Harness)

// WithKit liga o Harness aos fakes do kit (decisões, LLM, sessões, relógio).
func WithKit(k *Kit) HarnessOption { return func(h *Harness) { h.kit = k } }

// WithFlows informa os fluxos, para as expectativas sobre o rascunho (ExpectDraft).
func WithFlows(f ...flow.Flow) HarnessOption {
	return func(h *Harness) { h.flows = append(h.flows, f...) }
}

// NewHarness cria o Harness sobre o Bot. Sem WithKit, só as expectativas que não
// dependem dos fakes funcionam.
func NewHarness(t *testing.T, bot *gobotlib.Bot, opts ...HarnessOption) *Harness {
	t.Helper()
	h := &Harness{t: t, bot: bot, user: gobotlib.Participant{ID: "user-1"}}
	for _, o := range opts {
		o(h)
	}
	return h
}

// Kit devolve o kit do Harness.
func (h *Harness) Kit() *Kit {
	h.t.Helper()
	if h.kit == nil {
		h.t.Fatal("gobotlibtest: o Harness foi criado sem WithKit")
	}
	return h.kit
}

// Decisions devolve o fake de decisões, para roteirizar as respostas.
func (h *Harness) Decisions() *DecisionModel { h.t.Helper(); return h.Kit().Decisions }

// LLM devolve o fake de LLM, para roteirizar os turnos.
func (h *Harness) LLM() *LLM { h.t.Helper(); return h.Kit().LLM }

// ConversationKey devolve a chave da conversa do usuário do Harness.
func (h *Harness) ConversationKey() string { return h.inbound(gobotlib.Text{}).ConversationKey() }

func (h *Harness) now() time.Time {
	if h.kit != nil {
		return h.kit.Clock.Now()
	}
	return Epoch()
}

func (h *Harness) inbound(c gobotlib.Content) gobotlib.InboundMessage {
	h.seq++
	return gobotlib.InboundMessage{ID: fmt.Sprintf("msg-%d", h.seq), Channel: "test", AccountID: "acct", From: h.user, Timestamp: h.now(), Content: c}
}

// Turn é o resultado de um turno, com expectativas encadeáveis.
type Turn struct {
	h *Harness
	// Result é o resultado devolvido pelo Bot (ou o coletado do runtime).
	Result gobotlib.Result
	// Err é o erro devolvido pelo Bot.
	Err error
}

// User envia uma mensagem de texto e devolve o turno. Erro do Bot falha o teste;
// use TryUser para testar erros.
func (h *Harness) User(text string) *Turn {
	h.t.Helper()
	tr := h.TryUser(text)
	if tr.Err != nil {
		h.t.Fatalf("Bot.Handle devolveu erro: %v", tr.Err)
	}
	return tr
}

// TryUser é como User, mas devolve o erro no Turn.
func (h *Harness) TryUser(text string) *Turn {
	h.t.Helper()
	return h.send(h.inbound(gobotlib.Text{Body: text}))
}

// Click simula o clique em um botão (payload).
func (h *Harness) Click(payload string) *Turn {
	h.t.Helper()
	tr := h.send(h.inbound(gobotlib.ButtonReply{ID: payload, Title: payload}))
	if tr.Err != nil {
		h.t.Fatalf("Bot.Handle devolveu erro: %v", tr.Err)
	}
	return tr
}

// Send envia uma mensagem qualquer (conteúdo livre) e devolve o turno.
func (h *Harness) Send(c gobotlib.Content) *Turn {
	h.t.Helper()
	return h.send(h.inbound(c))
}

// Resend reenvia exatamente a mesma mensagem (mesmo ID), para testar idempotência.
func (h *Harness) Resend(in gobotlib.InboundMessage) *Turn { h.t.Helper(); return h.send(in) }

// LastInbound devolve a última mensagem gerada pelo Harness.
func (h *Harness) LastInbound() gobotlib.InboundMessage {
	return gobotlib.InboundMessage{ID: fmt.Sprintf("msg-%d", h.seq), Channel: "test", AccountID: "acct", From: h.user}
}

func (h *Harness) send(in gobotlib.InboundMessage) *Turn {
	h.t.Helper()
	res, err := h.bot.Handle(context.Background(), in)
	return &Turn{h: h, Result: res, Err: err}
}

// UserVia envia a mensagem pelo Processor (debounce), sem processar ainda. Use
// Advance para avançar o relógio e ver as respostas.
func (h *Harness) UserVia(p *runtime.Processor, text string) *Turn {
	h.t.Helper()
	h.proc = p
	in := h.inbound(gobotlib.Text{Body: text})
	env := runtime.Envelope{Kind: runtime.KindInbound, Inbound: &in, ReceivedAt: h.now()}
	if err := p.Ingest(context.Background(), env); err != nil {
		h.t.Fatalf("Processor.Ingest: %v", err)
	}
	return &Turn{h: h}
}

// Advance avança o relógio. Com um Processor em uso (UserVia), processa as
// conversas vencidas e devolve as respostas publicadas na fila de saída do kit.
func (h *Harness) Advance(d time.Duration) *Turn {
	h.t.Helper()
	k := h.Kit()
	k.Clock.Advance(d)
	tr := &Turn{h: h}
	if h.proc == nil {
		return tr
	}
	if _, err := h.proc.ProcessDue(context.Background()); err != nil {
		tr.Err = err
		h.t.Fatalf("Processor.ProcessDue: %v", err)
	}
	for _, env := range k.Out.PopAll() {
		if env.Outbound != nil {
			tr.Result.Messages = append(tr.Result.Messages, *env.Outbound)
		}
	}
	return tr
}

// Texts devolve o texto de cada resposta.
func (t *Turn) Texts() []string {
	out := make([]string, 0, len(t.Result.Messages))
	for _, m := range t.Result.Messages {
		if m.Body != nil {
			out = append(out, m.Body.Plain())
		}
	}
	return out
}

// ExpectNoError falha o teste se o turno devolveu erro.
func (t *Turn) ExpectNoError() *Turn {
	t.h.t.Helper()
	if t.Err != nil {
		t.h.t.Fatalf("erro inesperado: %v", t.Err)
	}
	return t
}

// ExpectNoReply falha se houve alguma resposta.
func (t *Turn) ExpectNoReply() *Turn {
	t.h.t.Helper()
	if len(t.Result.Messages) != 0 {
		t.h.t.Fatalf("esperava nenhuma resposta, vieram: %q", t.Texts())
	}
	return t
}

// ExpectReplies confere o número de respostas.
func (t *Turn) ExpectReplies(n int) *Turn {
	t.h.t.Helper()
	if len(t.Result.Messages) != n {
		t.h.t.Fatalf("esperava %d respostas, vieram %d: %q", n, len(t.Result.Messages), t.Texts())
	}
	return t
}

// ExpectText confere que alguma resposta contém o trecho.
func (t *Turn) ExpectText(sub string) *Turn {
	t.h.t.Helper()
	for _, s := range t.Texts() {
		if strings.Contains(s, sub) {
			return t
		}
	}
	t.h.t.Fatalf("nenhuma resposta contém %q: %q", sub, t.Texts())
	return t
}

// ExpectMessage confere que alguma resposta é a mensagem do catálogo de chave
// key (com os parâmetros {x} livres). Exige WithKit.
func (t *Turn) ExpectMessage(key string) *Turn {
	t.h.t.Helper()
	tpl := t.h.Kit().Catalog.Text(key, "")
	if tpl == "" {
		t.h.t.Fatalf("a chave %q não existe no catálogo do kit", key)
	}
	re := regexp.MustCompile(`(?s)^` + regexp.MustCompile(`\\\{[A-Za-z_0-9]+\\\}`).ReplaceAllString(regexp.QuoteMeta(tpl), ".*") + `$`)
	for _, s := range t.Texts() {
		if re.MatchString(s) {
			return t
		}
	}
	t.h.t.Fatalf("nenhuma resposta é a mensagem %q (%q): %q", key, tpl, t.Texts())
	return t
}

// ExpectButton confere que alguma resposta traz um botão com o payload.
func (t *Turn) ExpectButton(payload string) *Turn {
	t.h.t.Helper()
	for _, m := range t.Result.Messages {
		if b, ok := m.Body.(gobotlib.OutboundButtons); ok {
			for _, btn := range b.Buttons {
				if btn.ID == payload {
					return t
				}
			}
		}
	}
	t.h.t.Fatalf("nenhuma resposta tem o botão %q", payload)
	return t
}

// ExpectEvent confere que o turno emitiu o evento.
func (t *Turn) ExpectEvent(name string) *Turn {
	t.h.t.Helper()
	for _, e := range t.Result.Events {
		if e.Name == name {
			return t
		}
	}
	t.h.t.Fatalf("evento %q não emitido: %v", name, t.Result.Events)
	return t
}

func (t *Turn) session() gobotlib.Session {
	t.h.t.Helper()
	s, ok, err := t.h.Kit().Sessions.Get(context.Background(), t.h.ConversationKey())
	if err != nil || !ok {
		t.h.t.Fatalf("sessão não encontrada (ok=%v err=%v)", ok, err)
	}
	return s
}

// ExpectState confere o estado da sessão.
func (t *Turn) ExpectState(state gobotlib.State) *Turn {
	t.h.t.Helper()
	if got := t.session().State; got != state {
		t.h.t.Fatalf("estado = %q, esperava %q", got, state)
	}
	return t
}

// ExpectDraft confere o valor (como exibido) de um campo do rascunho. Exige WithFlows.
func (t *Turn) ExpectDraft(field, want string) *Turn {
	t.h.t.Helper()
	s := t.session()
	for _, f := range t.h.flows {
		if f.Name == s.FlowName && f.Form != nil {
			got, err := f.Form.FieldValue(s.Draft, field)
			if err != nil {
				t.h.t.Fatalf("FieldValue(%s): %v", field, err)
			}
			if got != want {
				t.h.t.Fatalf("rascunho %s = %q, esperava %q", field, got, want)
			}
			return t
		}
	}
	t.h.t.Fatalf("fluxo %q não informado ao Harness (WithFlows)", s.FlowName)
	return t
}

// ExpectFilled confere se o campo está (ou não) entre os preenchidos.
func (t *Turn) ExpectFilled(field string, filled bool) *Turn {
	t.h.t.Helper()
	if got := t.session().IsFilled(field); got != filled {
		t.h.t.Fatalf("campo %q preenchido = %v, esperava %v", field, got, filled)
	}
	return t
}

// ExpectSubmissions confere quantos forms o SubmissionSink do kit gravou.
func (t *Turn) ExpectSubmissions(n int) *Turn {
	t.h.t.Helper()
	if got := len(t.h.Kit().Sink.Submissions()); got != n {
		t.h.t.Fatalf("submissões = %d, esperava %d", got, n)
	}
	return t
}

// Confirm clica no botão de confirmação do resumo.
func (h *Harness) Confirm() *Turn { h.t.Helper(); return h.Click(engine.PayloadConfirm) }
