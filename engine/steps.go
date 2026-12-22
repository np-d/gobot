package engine

import (
	"context"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/message"
)

// Payloads dos botões gerados pela lib. O form só é submetido pelo payload de
// confirmação, no caminho programado.
const (
	PayloadPrefix    = "gobotlib:"
	PayloadConfirm   = "gobotlib:confirm"
	PayloadEdit      = "gobotlib:edit"
	PayloadField     = "gobotlib:field:" // seguido do nome do campo
	PayloadCancel    = "gobotlib:cancel"
	PayloadCancelYes = "gobotlib:cancel:yes"
	PayloadCancelNo  = "gobotlib:cancel:no"
	PayloadValueYes  = "gobotlib:value:yes"
	PayloadValueNo   = "gobotlib:value:no"
)

// Comandos globais de texto.
const (
	CmdCancel = "cancelar"
	CmdHelp   = "ajuda"
	CmdHuman  = "humano"
)

// Command reconhece um comando global de texto (correspondência exata).
func Command(text string) string {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "cancelar", "cancela", "cancel":
		return CmdCancel
	case "ajuda", "help":
		return CmdHelp
	case "humano", "atendente", "falar com humano":
		return CmdHuman
	}
	return ""
}

func (e *Env) title(key, def string) string { return e.Catalog.Text(key, def) }

// YesNoButtons devolve os botões Sim/Não com os payloads informados.
func (e *Env) YesNoButtons(yes, no string) []domain.Button {
	return []domain.Button{{ID: yes, Title: e.title("button.yes", "Sim")}, {ID: no, Title: e.title("button.no", "Não")}}
}

func (e *Env) event(s *domain.Session, name string, fields map[string]string) domain.Event {
	return domain.Event{Name: name, ConversationKey: s.ConversationKey, MessageID: e.TraceID, Fields: fields}
}

// NewEvent cria um evento da conversa atual (sem dados do usuário em Fields).
func (e *Env) NewEvent(s *domain.Session, name string, fields map[string]string) domain.Event {
	return e.event(s, name, fields)
}

// FirstMissing devolve o primeiro campo obrigatório faltante ("" se não houver).
func FirstMissing(env *Env, s *domain.Session) string {
	if env.Flow.Form == nil {
		return ""
	}
	if m := env.Flow.Form.MissingFields(s.FilledFields); len(m) > 0 {
		return m[0]
	}
	return ""
}

// Ask devolve a pergunta do campo atual. Sem campo atual, escolhe o primeiro faltante.
func Ask(env *Env, s *domain.Session) []message.Message {
	if s.CurrentField == "" {
		s.CurrentField = FirstMissing(env, s)
	}
	fi, ok := env.Flow.Form.Field(s.CurrentField)
	if !ok {
		return ConfirmOrDone(env, s)
	}
	return []message.Message{{Key: fi.Ask, Mode: message.Fixed}}
}

// Advance leva a sessão ao próximo campo faltante e o pergunta; sem faltantes,
// vai para a confirmação.
func Advance(env *Env, s *domain.Session) []message.Message {
	if next := FirstMissing(env, s); next != "" {
		s.State, s.CurrentField = domain.StateCollecting, next
		return Ask(env, s)
	}
	return ConfirmOrDone(env, s)
}

// ConfirmOrDone coloca a sessão em confirming e devolve o resumo (Locked, com botões).
func ConfirmOrDone(env *Env, s *domain.Session) []message.Message {
	s.State, s.CurrentField = domain.StateConfirming, ""
	return []message.Message{ConfirmMessage(env, s)}
}

// ConfirmMessage monta o resumo de confirmação. É sempre Locked: nunca é
// reescrito por LLM.
func ConfirmMessage(env *Env, s *domain.Session) message.Message {
	lines, _ := env.Flow.Form.Summary(s.Draft, s.FilledFields)
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l.Label + ": " + l.Value)
	}
	return message.Message{
		Key: env.Flow.Form.ConfirmKey(), Mode: message.Locked, Params: map[string]string{"summary": b.String()},
		Buttons: []domain.Button{
			{ID: PayloadConfirm, Title: env.title("button.confirm", "Confirmar")},
			{ID: PayloadEdit, Title: env.title("button.edit", "Corrigir")},
			{ID: PayloadCancel, Title: env.title("button.cancel", "Cancelar")},
		},
	}
}

// Prompt devolve a mensagem fixa do passo atual: a pergunta do campo ou o
// resumo de confirmação. É o fallback que garante ao menos uma resposta por turno.
func Prompt(env *Env, s *domain.Session) []message.Message {
	if env.Flow.Form == nil {
		return []message.Message{{Key: "info.retry"}}
	}
	if s.State == domain.StateConfirming {
		return []message.Message{ConfirmMessage(env, s)}
	}
	return Ask(env, s)
}

// Accept grava o valor no rascunho pelo caminho único parse → validadores →
// acessor e marca o campo como preenchido. Em erro, a sessão não muda.
func Accept(env *Env, s *domain.Session, field, input string) (string, error) {
	draft, shown, err := env.Flow.Form.SetField(s.Draft, field, input)
	if err != nil {
		return "", err
	}
	s.Draft = draft
	s.MarkFilled(field)
	s.Attempts = 0
	s.PendingValue = nil
	return shown, nil
}

// Accepted cria o evento de campo aceito (só o nome do campo, nunca o valor).
func (e *Env) Accepted(s *domain.Session, field string) domain.Event {
	return e.event(s, domain.EventFieldAccepted, map[string]string{"field": field})
}

// Fail conta uma tentativa inválida: responde com a mensagem do erro e repete a
// pergunta; ao atingir MaxAttempts, oferece atendimento humano.
func Fail(env *Env, s *domain.Session, key, field string) StepResult {
	s.Attempts++
	ev := env.event(s, domain.EventFieldRejected, map[string]string{"field": field, "reason": key})
	if env.MaxAttempts > 0 && s.Attempts >= env.MaxAttempts {
		r := Handoff(env, s, "handoff.offer")
		r.Events = append([]domain.Event{ev}, r.Events...)
		return r
	}
	return StepResult{Messages: append([]message.Message{{Key: key}}, Prompt(env, s)...), Events: []domain.Event{ev}}
}

// Retry responde "não entendi" e repete o passo atual, contando uma tentativa.
func Retry(env *Env, s *domain.Session) StepResult {
	return Fail(env, s, "info.retry", s.CurrentField)
}

// Handoff encerra a conversa do bot e emite o evento handoff.
func Handoff(env *Env, s *domain.Session, key string) StepResult {
	s.State, s.AwaitingCancel, s.PendingValue = domain.StateCancelled, false, nil
	return StepResult{Messages: []message.Message{{Key: key, Mode: message.Locked}}, Events: []domain.Event{env.event(s, domain.EventHandoff, nil)}}
}

// DoCancel cancela a conversa. A sessão é mantida como cancelled até o TTL
// (idempotência), em vez de apagada.
func DoCancel(env *Env, s *domain.Session) StepResult {
	s.State, s.AwaitingCancel, s.PendingValue = domain.StateCancelled, false, nil
	return StepResult{Messages: []message.Message{{Key: "cancelled", Mode: message.Locked}}, Events: []domain.Event{env.event(s, domain.EventCancelled, nil)}}
}

// RequestCancel cancela direto se o rascunho está vazio; senão pede confirmação por botão.
func RequestCancel(env *Env, s *domain.Session) StepResult {
	if len(s.FilledFields) == 0 {
		return DoCancel(env, s)
	}
	s.AwaitingCancel = true
	return StepResult{Messages: []message.Message{{Key: "confirm.cancel", Mode: message.Locked, Buttons: env.YesNoButtons(PayloadCancelYes, PayloadCancelNo)}}}
}

// AskValueConfirmation guarda um valor provisório (faixa BandConfirm) e pede a
// confirmação do usuário por botões. O valor já passou pelos validadores, mas
// só entra no rascunho depois do "sim".
func AskValueConfirmation(env *Env, s *domain.Session, field, input, shown string) message.Message {
	fi, _ := env.Flow.Form.Field(field)
	s.PendingValue = &domain.PendingValue{Field: field, Value: input}
	label := fi.Label
	if label == "" {
		label = field
	}
	return message.Message{Key: "confirm.value", Params: map[string]string{"field": label, "value": shown}, Mode: message.Locked, Buttons: env.YesNoButtons(PayloadValueYes, PayloadValueNo)}
}

// EditMenu monta a lista de campos para correção.
func EditMenu(env *Env, s *domain.Session) message.Message {
	var btns []domain.Button
	for _, f := range env.Flow.Form.Fields() {
		if s.IsFilled(f.Name) {
			btns = append(btns, domain.Button{ID: PayloadField + f.Name, Title: f.Label})
		}
	}
	return message.Message{Key: "edit.which", Mode: message.Locked, Buttons: btns}
}

// GoToField volta a coleta para um campo (correção).
func GoToField(env *Env, s *domain.Session, field string) []message.Message {
	s.State, s.CurrentField, s.Attempts, s.PendingValue = domain.StateCollecting, field, 0, nil
	return Ask(env, s)
}

// HandleButton trata os payloads da lib. Botões sempre seguem o caminho fixo,
// sem nenhum modelo. handled=false indica que a mensagem não é um payload da lib.
func HandleButton(env *Env, s *domain.Session, in domain.InboundMessage) (StepResult, bool) {
	p := in.Payload()
	if !strings.HasPrefix(p, PayloadPrefix) {
		return StepResult{}, false
	}
	stale := func() (StepResult, bool) { return StepResult{Messages: Prompt(env, s)}, true }
	switch {
	case p == PayloadConfirm:
		if s.State != domain.StateConfirming {
			return stale()
		}
		return StepResult{Submit: true, Messages: []message.Message{{Key: "confirm.done", Mode: message.Locked}}}, true
	case p == PayloadEdit:
		if s.State != domain.StateConfirming {
			return stale()
		}
		return StepResult{Messages: []message.Message{EditMenu(env, s)}}, true
	case strings.HasPrefix(p, PayloadField):
		name := strings.TrimPrefix(p, PayloadField)
		if _, ok := env.Flow.Form.Field(name); !ok || !s.Active() {
			return stale()
		}
		return StepResult{Messages: GoToField(env, s, name)}, true
	case p == PayloadCancel:
		return RequestCancel(env, s), true
	case p == PayloadCancelYes:
		if !s.AwaitingCancel {
			return stale()
		}
		return DoCancel(env, s), true
	case p == PayloadCancelNo:
		s.AwaitingCancel = false
		return StepResult{Messages: append([]message.Message{{Key: "confirm.cancel_kept"}}, Prompt(env, s)...)}, true
	case p == PayloadValueYes:
		pv := s.PendingValue
		if pv == nil || s.State != domain.StateCollecting {
			return stale()
		}
		if _, err := Accept(env, s, pv.Field, pv.Value); err != nil {
			s.PendingValue = nil
			return Fail(env, s, form.ErrorKey(err), pv.Field), true
		}
		return StepResult{Messages: Advance(env, s), Events: []domain.Event{env.Accepted(s, pv.Field)}}, true
	case p == PayloadValueNo:
		s.PendingValue = nil
		return StepResult{Messages: Prompt(env, s)}, true
	}
	return stale()
}

// BuildState monta o estado enviado aos modelos de decisão: estado do form,
// últimas mensagens e a mensagem atual (nunca o histórico inteiro).
func BuildState(env *Env, s *domain.Session, in domain.InboundMessage) decision.State {
	st := decision.State{Message: in.PlainText()}
	if f := env.Flow.Form; f != nil {
		fs := &decision.FormState{Name: f.Name(), Filled: map[string]string{}, Current: s.CurrentField, Missing: f.MissingFields(s.FilledFields)}
		for _, name := range s.FilledFields {
			if v, err := f.FieldValue(s.Draft, name); err == nil {
				fs.Filled[name] = v
			}
		}
		st.Form = fs
	}
	for _, e := range env.History {
		role := "user"
		if e.Direction == domain.DirectionOut {
			role = "bot"
		}
		st.History = append(st.History, decision.HistoryLine{Role: role, Text: e.Text})
	}
	return st
}

// Candidate é um valor candidato a entrar no rascunho, vindo de extração ou do LLM.
type Candidate struct {
	Field form.FieldInfo
	Value string
	// Band é a faixa combinada (a pior entre extração e verificação).
	Band decision.Band
	Span *decision.Span
}

// Verify aplica a política form.Verify de cada campo (A-16). VerifyNever e
// VerifySkipOnAct (com a extração já em BandAct) pulam o verificador; os demais
// vão numa única chamada ao papel Verifier. Falha ou recusa do verificador leva
// o candidato a BandReject (falha fechada). Sem Decider, não há verificação.
func Verify(ctx context.Context, env *Env, st decision.State, cands []Candidate) []Candidate {
	if env.Decider == nil {
		return cands
	}
	qs := map[string]decision.Question{}
	for _, c := range cands {
		if c.Band == decision.BandReject || c.Field.Verify == form.VerifyNever || (c.Field.Verify == form.VerifySkipOnAct && c.Band == decision.BandAct) {
			continue
		}
		qs[decision.PrefixVerify+c.Field.Name] = decision.VerifyQuestion(decision.FieldSpec{Name: c.Field.Name, Describe: c.Field.Describe}, c.Value)
	}
	if len(qs) == 0 {
		return cands
	}
	answers, err := env.Decider.Ask(ctx, decision.RoleVerifier, st, qs, decision.WithTrace(env.TraceID))
	out := make([]Candidate, len(cands))
	copy(out, cands)
	for i, c := range out {
		key := decision.PrefixVerify + c.Field.Name
		if _, asked := qs[key]; !asked {
			continue
		}
		if err != nil {
			out[i].Band = decision.BandReject
			continue
		}
		yes, band := decision.EvalNoul(answers[key], c.Field.Bands)
		if !yes {
			out[i].Band = decision.BandReject
			continue
		}
		out[i].Band = c.Band.Worse(band)
		env.Decider.Outcome(ctx, env.TraceID, decision.RoleVerifier, key, band, "verified")
	}
	return out
}
