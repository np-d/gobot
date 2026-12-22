package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

type builtin struct {
	spec tool.Spec
	pre  func(tc tool.Context, c tool.Call) error
	run  func(ctx context.Context, tc tool.Context, c tool.Call) (tool.Result, error)
}

func (b builtin) Spec() tool.Spec { return b.spec }
func (b builtin) Execute(ctx context.Context, tc tool.Context, c tool.Call) (tool.Result, error) {
	return b.run(ctx, tc, c)
}
func (b builtin) Precondition(tc tool.Context, c tool.Call) error {
	if b.pre == nil {
		return nil
	}
	return b.pre(tc, c)
}

var formStates = []domain.State{domain.StateCollecting, domain.StateConfirming}

// builtins devolve as ferramentas embutidas do agente. Nenhuma delas grava o
// form: o submit é exclusivo do botão "Confirmar".
func builtins(env *engine.Env, ts *turnState) []tool.Tool {
	hasForm := func(tc tool.Context, _ tool.Call) error {
		if tc.Form == nil {
			return errors.New("o fluxo não tem formulário")
		}
		return nil
	}
	out := []tool.Tool{
		builtin{
			spec: tool.Spec{Name: "reply", Description: "Responde ao usuário com texto e encerra o turno.", Terminal: true,
				Schema: json.RawMessage(`{"type":"object","required":["text"],"properties":{"text":{"type":"string","minLength":1}}}`)},
			run: func(_ context.Context, _ tool.Context, c tool.Call) (tool.Result, error) {
				var a struct{ Text string }
				_ = json.Unmarshal(c.Args, &a)
				return tool.Result{Content: "enviado", Replies: []message.Message{message.Free(strings.TrimSpace(a.Text))}}, nil
			},
		},
		builtin{
			spec: tool.Spec{Name: "send_message", Description: "Envia uma mensagem do catálogo pela chave e encerra o turno.", Terminal: true,
				Schema: json.RawMessage(`{"type":"object","required":["key"],"properties":{"key":{"type":"string","minLength":1},"params":{"type":"object"},"mode":{"type":"string","enum":["fixed","tailored","locked"]}}}`)},
			pre: func(_ tool.Context, c tool.Call) error {
				var a struct{ Key string }
				_ = json.Unmarshal(c.Args, &a)
				if !env.Catalog.Has(a.Key) {
					return fmt.Errorf("mensagem %q não existe no catálogo", a.Key)
				}
				return nil
			},
			run: func(_ context.Context, _ tool.Context, c tool.Call) (tool.Result, error) {
				var a struct {
					Key    string
					Params map[string]string
					Mode   string
				}
				_ = json.Unmarshal(c.Args, &a)
				mode := message.Fixed
				switch a.Mode {
				case "tailored":
					mode = message.Tailored
				case "locked":
					mode = message.Locked
				}
				return tool.Result{Content: "enviado", Replies: []message.Message{{Key: a.Key, Params: a.Params, Mode: mode}}}, nil
			},
		},
		builtin{
			spec: tool.Spec{Name: "cancel", Description: "Cancela o atendimento (com rascunho preenchido, pede confirmação ao usuário por botão) e encerra o turno.", Terminal: true},
			run: func(_ context.Context, tc tool.Context, _ tool.Call) (tool.Result, error) {
				r := engine.RequestCancel(env, tc.Session)
				ts.events = append(ts.events, r.Events...)
				return tool.Result{Content: "cancelamento tratado", Replies: r.Messages}, nil
			},
		},
		builtin{
			spec: tool.Spec{Name: "handoff_human", Description: "Encaminha o usuário a um atendente humano e encerra o turno.", Terminal: true},
			run: func(_ context.Context, tc tool.Context, _ tool.Call) (tool.Result, error) {
				r := engine.Handoff(env, tc.Session, "handoff.human")
				ts.events = append(ts.events, r.Events...)
				return tool.Result{Content: "encaminhado", Replies: r.Messages}, nil
			},
		},
	}
	if env.Flow.Form != nil {
		out = append(out,
			builtin{
				spec: tool.Spec{Name: "set_fields", Description: "Registra valores informados pelo usuário nesta mensagem. Cada valor passa por parse, validadores, ancoragem e verificador antes de entrar no rascunho.", States: formStates,
					Schema: json.RawMessage(`{"type":"object","required":["fields"],"properties":{"fields":{"type":"object"}}}`)},
				pre: hasForm,
				run: func(ctx context.Context, tc tool.Context, c tool.Call) (tool.Result, error) {
					return setFields(ctx, env, ts, tc, c)
				},
			},
			builtin{
				spec: tool.Spec{Name: "clear_field", Description: "Apaga o valor de um campo para que seja informado de novo.", States: formStates,
					Schema: json.RawMessage(`{"type":"object","required":["name"],"properties":{"name":{"type":"string","minLength":1}}}`)},
				pre: hasForm,
				run: func(_ context.Context, tc tool.Context, c tool.Call) (tool.Result, error) {
					var a struct{ Name string }
					_ = json.Unmarshal(c.Args, &a)
					d, err := tc.Form.ClearField(tc.Session.Draft, a.Name)
					if err != nil {
						return tool.Result{}, err
					}
					tc.Session.Draft = d
					tc.Session.Unfill(a.Name)
					tc.Session.State, tc.Session.CurrentField = domain.StateCollecting, a.Name
					return tool.Result{Content: "campo " + a.Name + " apagado"}, nil
				},
			},
			builtin{
				spec: tool.Spec{Name: "request_confirmation", Description: "Envia o resumo com os botões Confirmar, Corrigir e Cancelar e encerra o turno. Só vale com todos os campos preenchidos.", Terminal: true, States: formStates},
				pre: func(tc tool.Context, _ tool.Call) error {
					if tc.Form == nil {
						return errors.New("o fluxo não tem formulário")
					}
					if m := tc.Form.MissingFields(tc.Session.FilledFields); len(m) > 0 {
						return fmt.Errorf("faltam campos: %s", strings.Join(m, ", "))
					}
					return nil
				},
				run: func(_ context.Context, tc tool.Context, _ tool.Call) (tool.Result, error) {
					return tool.Result{Content: "resumo enviado", Replies: engine.ConfirmOrDone(env, tc.Session)}, nil
				},
			},
		)
	}
	if env.Knowledge != nil {
		out = append(out, builtin{
			spec: tool.Spec{Name: "search_knowledge", Description: "Busca trechos na base de conhecimento (somente leitura).",
				Schema: json.RawMessage(`{"type":"object","required":["query"],"properties":{"query":{"type":"string","minLength":1}}}`)},
			run: func(ctx context.Context, _ tool.Context, c tool.Call) (tool.Result, error) {
				var a struct{ Query string }
				_ = json.Unmarshal(c.Args, &a)
				snips, err := env.Knowledge.Search(ctx, a.Query, 3)
				if err != nil {
					return tool.Result{}, err
				}
				var b strings.Builder
				for _, s := range snips {
					b.WriteString("- " + s.Text + "\n")
				}
				if b.Len() == 0 {
					return tool.Result{Content: "nada encontrado"}, nil
				}
				return tool.Result{Content: b.String()}, nil
			},
		})
	}
	return out
}

// setFields grava valores no rascunho pelo caminho parse → validadores →
// ancoragem → verificador (conforme form.Verify) → acessor. O modelo nunca
// grava direto: valores que falham em qualquer etapa voltam como erro.
func setFields(ctx context.Context, env *engine.Env, ts *turnState, tc tool.Context, c tool.Call) (tool.Result, error) {
	var a struct{ Fields map[string]any }
	if err := json.Unmarshal(c.Args, &a); err != nil {
		return tool.Result{}, err
	}
	names := make([]string, 0, len(a.Fields))
	for k := range a.Fields {
		names = append(names, k)
	}
	sort.Strings(names)
	s := tc.Session
	text := tc.Message.PlainText()
	var report []string
	var cands []engine.Candidate
	for _, n := range names {
		fi, ok := tc.Form.Field(n)
		if !ok {
			report = append(report, n+": campo inexistente")
			continue
		}
		v := strings.TrimSpace(fmt.Sprint(a.Fields[n]))
		if _, _, err := tc.Form.SetField(s.Draft, n, v); err != nil {
			report = append(report, n+": inválido ("+err.Error()+")")
			ts.events = append(ts.events, env.NewEvent(s, domain.EventFieldRejected, map[string]string{"field": n, "reason": form.ErrorKey(err)}))
			continue
		}
		if fi.Kind != form.KindOneOf && !form.Anchor(fi.Extract.Kind, v, text, nil) {
			report = append(report, n+": o valor não aparece na mensagem do usuário")
			continue
		}
		if fi.Verify == form.VerifySkipOnAct {
			fi.Verify = form.VerifyAlways // no agente não há faixa de extração para pular
		}
		cands = append(cands, engine.Candidate{Field: fi, Value: v, Band: decision.BandAct})
	}
	if len(cands) > 0 {
		cands = engine.Verify(ctx, env, engine.BuildState(env, s, tc.Message), cands)
	}
	accepted := false
	for _, cd := range cands {
		if cd.Band != decision.BandAct {
			report = append(report, cd.Field.Name+": não verificado; peça ao usuário para confirmar o valor")
			continue
		}
		if _, err := engine.Accept(env, s, cd.Field.Name, cd.Value); err != nil {
			report = append(report, cd.Field.Name+": inválido ("+err.Error()+")")
			continue
		}
		accepted = true
		report = append(report, cd.Field.Name+": aceito")
		ts.events = append(ts.events, env.Accepted(s, cd.Field.Name))
	}
	if accepted {
		s.State = domain.StateCollecting
		s.CurrentField = engine.FirstMissing(env, s)
	}
	return tool.Result{Content: strings.Join(report, "; "), IsError: !accepted && len(report) > 0}, nil
}
