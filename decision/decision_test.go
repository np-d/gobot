package decision_test

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/internal/domain"
)

type fakeModel struct {
	mu    sync.Mutex
	calls []decision.Request
	fn    func(ctx context.Context, req decision.Request) (decision.Response, error)
}

func (f *fakeModel) Decide(ctx context.Context, req decision.Request) (decision.Response, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	f.mu.Unlock()
	return f.fn(ctx, req)
}

type auditSink struct {
	mu   sync.Mutex
	recs []decision.AuditRecord
}

func (a *auditSink) Record(_ context.Context, r decision.AuditRecord) {
	a.mu.Lock()
	a.recs = append(a.recs, r)
	a.mu.Unlock()
}

func ptr[T any](v T) *T { return &v }

func ok(answers map[string]decision.Answer) func(context.Context, decision.Request) (decision.Response, error) {
	return func(context.Context, decision.Request) (decision.Response, error) {
		return decision.Response{Answers: answers, RequestID: "r1", Model: "m"}, nil
	}
}

var noul = map[string]decision.Question{"q": {Kind: decision.KindNoul, Instructions: "?"}}

func TestNewDeciderValidation(t *testing.T) {
	if _, err := decision.NewDecider(nil); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("err = %v", err)
	}
	m := &fakeModel{fn: ok(nil)}
	if _, err := decision.NewDecider(m, decision.WithTimeout(-1)); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("err = %v", err)
	}
}

func TestAskResolvesRoleAndFailsClosed(t *testing.T) {
	m := &fakeModel{fn: ok(map[string]decision.Answer{
		"noul":    {Kind: decision.KindNoul, P: 0.9},
		"choice":  {Kind: decision.KindChoice, Choice: "a"},
		"badopt":  {Kind: decision.KindChoice, Choice: "zzz"},
		"kind":    {Kind: decision.KindNoul, P: 0.5},
		"refused": {Kind: decision.KindNoul, Refused: true, P: 1},
		"nan":     {Kind: decision.KindNoul, P: math.NaN()},
		"score":   {Kind: decision.KindScore, Score: 1},
		"badscor": {Kind: decision.KindScore, Score: -1},
		"extract": {Kind: decision.KindExtract, Value: ptr("x")},
	})}
	d, err := decision.NewDecider(m, decision.WithRoleModel(decision.RoleRouter, "router-1"))
	if err != nil {
		t.Fatal(err)
	}
	qs := map[string]decision.Question{
		"noul":    {Kind: decision.KindNoul},
		"choice":  {Kind: decision.KindChoice, Options: []decision.Option{{ID: "a"}}},
		"badopt":  {Kind: decision.KindChoice, Options: []decision.Option{{ID: "a"}}},
		"kind":    {Kind: decision.KindChoice, Options: []decision.Option{{ID: "a"}}},
		"refused": {Kind: decision.KindNoul},
		"nan":     {Kind: decision.KindNoul},
		"score":   {Kind: decision.KindScore, Levels: []string{"x", "y"}},
		"badscor": {Kind: decision.KindScore, Levels: []string{"x"}},
		"extract": {Kind: decision.KindExtract},
		"missing": {Kind: decision.KindNoul},
	}
	got, err := d.Ask(context.Background(), decision.RoleRouter, decision.State{Message: "oi"}, qs, decision.WithTrace("w1"))
	if err != nil {
		t.Fatal(err)
	}
	wantRefused := map[string]bool{"badopt": true, "kind": true, "refused": true, "nan": true, "badscor": true, "missing": true}
	for k := range qs {
		if got[k].Refused != wantRefused[k] {
			t.Errorf("%s: Refused = %v", k, got[k].Refused)
		}
	}
	if m.calls[0].Model != "router-1" || m.calls[0].TraceID != "w1" || m.calls[0].RefDate.IsZero() {
		t.Fatalf("request = %+v", m.calls[0])
	}
	if out, err := d.Ask(context.Background(), decision.RoleRouter, decision.State{}, nil); err != nil || len(out) != 0 {
		t.Fatal("sem perguntas não chama o modelo")
	}
}

func TestAskTimeoutAndFallback(t *testing.T) {
	slow := func(ctx context.Context, _ decision.Request) (decision.Response, error) {
		<-ctx.Done()
		return decision.Response{}, ctx.Err()
	}
	ans := map[string]decision.Answer{"q": {Kind: decision.KindNoul, P: 0.8}}
	t.Run("sem reserva", func(t *testing.T) {
		d, _ := decision.NewDecider(&fakeModel{fn: slow}, decision.WithTimeout(10*time.Millisecond))
		_, err := d.Ask(context.Background(), decision.RoleRouter, decision.State{}, noul)
		if !errors.Is(err, domain.ErrDecisionUnavailable) || !decision.IsUnavailable(err) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("com reserva", func(t *testing.T) {
		fb := &fakeModel{fn: ok(ans)}
		sink := &auditSink{}
		d, _ := decision.NewDecider(&fakeModel{fn: slow}, decision.WithTimeout(10*time.Millisecond), decision.WithFallbackModel(fb), decision.WithAudit(sink))
		got, err := d.Ask(context.Background(), decision.RoleRouter, decision.State{Message: "dado do cliente"}, noul)
		if err != nil || got["q"].P != 0.8 || len(fb.calls) != 1 {
			t.Fatalf("got %v err %v", got, err)
		}
		if len(sink.recs) != 2 || !sink.recs[1].UsedFallback {
			t.Fatalf("auditoria = %+v", sink.recs)
		}
	})
	t.Run("erro e reserva também falha", func(t *testing.T) {
		boom := func(context.Context, decision.Request) (decision.Response, error) {
			return decision.Response{}, errors.New("boom")
		}
		d, _ := decision.NewDecider(&fakeModel{fn: boom}, decision.WithFallbackModel(&fakeModel{fn: boom}))
		if _, err := d.Ask(context.Background(), decision.RoleRouter, decision.State{}, noul); !decision.IsUnavailable(err) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("contexto cancelado não usa reserva", func(t *testing.T) {
		fb := &fakeModel{fn: ok(ans)}
		d, _ := decision.NewDecider(&fakeModel{fn: slow}, decision.WithFallbackModel(fb))
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := d.Ask(ctx, decision.RoleRouter, decision.State{}, noul); err == nil || len(fb.calls) != 0 {
			t.Fatalf("err = %v calls = %d", err, len(fb.calls))
		}
	})
}

func TestAuditNeverContainsStateOrValues(t *testing.T) {
	sink := &auditSink{}
	m := &fakeModel{fn: ok(map[string]decision.Answer{"e": {Kind: decision.KindExtract, Value: ptr("segredo@ex.com")}})}
	d, _ := decision.NewDecider(m, decision.WithAudit(sink))
	_, _ = d.Ask(context.Background(), decision.RoleExtractor, decision.State{Message: "meu cpf 123"}, map[string]decision.Question{"e": {Kind: decision.KindExtract}})
	d.Outcome(context.Background(), "w1", decision.RoleExtractor, "e", decision.BandAct, "accepted")
	if len(sink.recs) != 2 || sink.recs[1].Type != "outcome" || sink.recs[1].Band != decision.BandAct {
		t.Fatalf("recs = %+v", sink.recs)
	}
	for _, r := range sink.recs {
		s := strings.Join(r.Questions, ",") + r.Action + r.Key
		if strings.Contains(s, "segredo") || strings.Contains(s, "123") {
			t.Fatal("auditoria vazou dados")
		}
		for _, a := range r.Answers {
			if !a.HasValue {
				t.Fatal("HasValue deveria indicar o valor sem expô-lo")
			}
		}
	}
}

func TestAskParallelUsesTwoCallsInParallel(t *testing.T) {
	var mu sync.Mutex
	inflight, maxInflight := 0, 0
	release := make(chan struct{})
	m := &fakeModel{fn: func(ctx context.Context, req decision.Request) (decision.Response, error) {
		mu.Lock()
		inflight++
		if inflight > maxInflight {
			maxInflight = inflight
		}
		both := inflight == 2
		mu.Unlock()
		if both {
			close(release)
		}
		select {
		case <-release:
		case <-ctx.Done():
			return decision.Response{}, ctx.Err()
		}
		answers := map[string]decision.Answer{}
		for k, q := range req.Questions {
			answers[k] = decision.Answer{Kind: q.Kind, P: 0.7}
		}
		return decision.Response{Answers: answers}, nil
	}}
	d, _ := decision.NewDecider(m, decision.WithRoleModel(decision.RoleRouter, "r"), decision.WithRoleModel(decision.RoleExtractor, "e"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res := d.AskParallel(ctx, decision.State{},
		map[string]decision.Question{"rota": {Kind: decision.KindNoul}},
		map[string]decision.Question{"extrai_x": {Kind: decision.KindNoul}})
	if res.RouterErr != nil || res.ExtractorErr != nil || len(res.Router) != 1 || len(res.Extractor) != 1 {
		t.Fatalf("res = %+v", res)
	}
	if maxInflight != 2 || len(m.calls) != 2 {
		t.Fatalf("maxInflight = %d calls = %d (sempre duas chamadas, em paralelo)", maxInflight, len(m.calls))
	}
	models := map[string]bool{m.calls[0].Model: true, m.calls[1].Model: true}
	if !models["r"] || !models["e"] {
		t.Fatalf("modelos por papel = %v", models)
	}
	// Só uma das partes.
	one := d.AskParallel(ctx, decision.State{}, nil, nil)
	if one.Router != nil || one.Extractor != nil {
		t.Fatal("sem perguntas não há chamadas")
	}
}

func TestBandsAndEvaluation(t *testing.T) {
	b := decision.Bands{Act: 0.9, Reject: 0.6}
	if b.Validate() != nil || (decision.Bands{Act: 0.5, Reject: 0.6}).Validate() == nil || (decision.Bands{Act: 1.5}).Validate() == nil || (decision.Bands{Reject: -1}).Validate() == nil {
		t.Fatal("Validate")
	}
	if !(decision.Bands{}).IsZero() || b.IsZero() {
		t.Fatal("IsZero")
	}
	cls := []struct {
		conf float64
		want decision.Band
	}{{0.95, decision.BandAct}, {0.9, decision.BandAct}, {0.7, decision.BandConfirm}, {0.6, decision.BandConfirm}, {0.59, decision.BandReject}}
	for _, c := range cls {
		if got := b.Classify(c.conf); got != c.want {
			t.Errorf("Classify(%v) = %v", c.conf, got)
		}
	}
	if decision.BandAct.Worse(decision.BandReject) != decision.BandReject || decision.BandReject.Worse(decision.BandAct) != decision.BandReject {
		t.Fatal("Worse")
	}
	for _, x := range []decision.Band{decision.BandAct, decision.BandConfirm, decision.BandReject} {
		if x.String() == "" {
			t.Fatal("String")
		}
	}

	// Noul
	if yes, band := decision.EvalNoul(decision.Answer{Kind: decision.KindNoul, P: 0.95}, b); !yes || band != decision.BandAct {
		t.Fatal("noul sim")
	}
	if yes, band := decision.EvalNoul(decision.Answer{Kind: decision.KindNoul, P: 0.05}, b); yes || band != decision.BandAct {
		t.Fatal("noul não com confiança 0,95")
	}
	if _, band := decision.EvalNoul(decision.Answer{Kind: decision.KindNoul, P: 0.5}, b); band != decision.BandReject {
		t.Fatal("noul 0,5 é rejeitado")
	}
	if _, band := decision.EvalNoul(decision.Answer{Kind: decision.KindNoul, Refused: true, P: 1}, b); band != decision.BandReject {
		t.Fatal("recusa é BandReject")
	}
	if _, band := decision.EvalNoul(decision.Answer{Kind: decision.KindChoice, P: 1}, b); band != decision.BandReject {
		t.Fatal("tipo errado é BandReject")
	}

	// Choice: probabilidade e Confidence, vale a pior.
	ch := decision.Answer{Kind: decision.KindChoice, Choice: "a", Probabilities: map[string]float64{"a": 0.95, "b": 0.05}}
	if c, band := decision.EvalChoice(ch, b); c != "a" || band != decision.BandAct {
		t.Fatal("choice act")
	}
	ch.Confidence = ptr(0.7)
	if _, band := decision.EvalChoice(ch, b); band != decision.BandConfirm {
		t.Fatal("Confidence baixa rebaixa a faixa")
	}
	if _, band := decision.EvalChoice(decision.Answer{Kind: decision.KindChoice, Choice: "a"}, b); band != decision.BandReject {
		t.Fatal("sem probabilidade nem confiança")
	}
	if _, band := decision.EvalChoice(decision.Answer{Kind: decision.KindChoice, Choice: "a", Confidence: ptr(0.99)}, b); band != decision.BandAct {
		t.Fatal("só Confidence")
	}
	if c, band := decision.EvalChoice(decision.Answer{Kind: decision.KindChoice, Refused: true, Choice: "a"}, b); c != "" || band != decision.BandReject {
		t.Fatal("choice recusado")
	}

	// Score
	levels := decision.FrustrationLevels()
	sc := decision.Answer{Kind: decision.KindScore, Score: 2.6, Probabilities: map[string]float64{"alta": 0.92}}
	if l, band := decision.EvalScore(sc, levels, b); l != "alta" || band != decision.BandAct {
		t.Fatalf("score = %q %v", l, band)
	}
	sc.Score = 99
	if l, _ := decision.EvalScore(sc, levels, b); l != "alta" {
		t.Fatal("score acima do limite")
	}
	sc.Score = -3
	if l, _ := decision.EvalScore(sc, levels, b); l != "nenhuma" {
		t.Fatal("score abaixo do limite")
	}
	if _, band := decision.EvalScore(decision.Answer{Kind: decision.KindScore}, nil, b); band != decision.BandReject {
		t.Fatal("sem níveis")
	}

	// Extract
	ex := decision.Answer{Kind: decision.KindExtract, Value: ptr("v"), PNull: ptr(0.02)}
	if v, band := decision.EvalExtract(ex, b); v != "v" || band != decision.BandAct {
		t.Fatal("extract act")
	}
	ex.Confidence = ptr(0.65)
	if _, band := decision.EvalExtract(ex, b); band != decision.BandConfirm {
		t.Fatal("extract confiança baixa")
	}
	if _, band := decision.EvalExtract(decision.Answer{Kind: decision.KindExtract, Value: ptr("v"), PNull: ptr(0.9)}, b); band != decision.BandReject {
		t.Fatal("PNull alto")
	}
	if _, band := decision.EvalExtract(decision.Answer{Kind: decision.KindExtract, Value: ptr("v")}, b); band != decision.BandConfirm {
		t.Fatal("sem PNull nem Confidence nunca age sozinho")
	}
	if _, band := decision.EvalExtract(decision.Answer{Kind: decision.KindExtract}, b); band != decision.BandReject {
		t.Fatal("sem valor")
	}
	if _, band := decision.EvalExtract(decision.Answer{Kind: decision.KindExtract, Refused: true, Value: ptr("v")}, b); band != decision.BandReject {
		t.Fatal("recusa")
	}
}

type fakeForm struct{ fields []decision.FieldSpec }

func (f fakeForm) Name() string                         { return "f" }
func (f fakeForm) DecisionFields() []decision.FieldSpec { return f.fields }

func TestTurnQuestions(t *testing.T) {
	f := fakeForm{fields: []decision.FieldSpec{
		{Name: "nome", Describe: "nome completo"},
		{Name: "plano", Describe: "plano", Options: []decision.Option{{ID: "a"}, {ID: "b"}}},
		{Name: "email", Describe: "e-mail", Extract: decision.ExtractSpec{Kind: decision.ExtractText}},
	}}
	s := domain.Session{State: domain.StateCollecting, CurrentField: "plano", FilledFields: []string{"nome"}}
	qs := decision.TurnQuestions(f, s)
	for _, k := range []string{"rota", "tem_valor_campo_atual", "campo_a_corrigir", "frustracao", "extrai_plano", "extrai_email"} {
		if _, ok := qs[k]; !ok {
			t.Errorf("faltou %s", k)
		}
	}
	if _, ok := qs["extrai_nome"]; ok {
		t.Fatal("campo preenchido não é extraído")
	}
	if qs["extrai_plano"].Kind != decision.KindChoice || qs["extrai_email"].Kind != decision.KindExtract {
		t.Fatal("OneOf vira Choice; texto vira Extract")
	}
	for _, o := range qs["rota"].Options {
		if o.ID == "confirmar" || o.ID == decision.ActionOpenTask {
			t.Fatalf("opção indevida: %s", o.ID)
		}
		if o.Description == "" {
			t.Fatalf("opção sem descrição: %s", o.ID)
		}
	}
	if len(qs["campo_a_corrigir"].Options) != 1 {
		t.Fatal("campo_a_corrigir lista só os preenchidos")
	}

	qs = decision.TurnQuestions(f, s, decision.WithOpenTask(true), decision.WithoutFrustration(), decision.WithExactValue())
	if _, ok := qs["frustracao"]; ok {
		t.Fatal("frustração omitida")
	}
	if _, ok := qs["mensagem_e_o_valor"]; !ok {
		t.Fatal("mensagem_e_o_valor")
	}
	found := false
	for _, o := range qs["rota"].Options {
		found = found || o.ID == decision.ActionOpenTask
	}
	if !found {
		t.Fatal("tarefa_aberta deveria estar na allowlist")
	}

	s.State = domain.StateConfirming
	qs = decision.TurnQuestions(f, s, decision.WithOpenTask(true))
	for k := range qs {
		if strings.HasPrefix(k, "extrai_") || k == "tem_valor_campo_atual" {
			t.Fatalf("em confirming não há %s", k)
		}
	}
	for _, o := range qs["rota"].Options {
		if o.ID == decision.ActionAnswerField || o.ID == decision.ActionOpenTask {
			t.Fatalf("ação %s não é permitida em confirming", o.ID)
		}
	}
}

func TestRolesAndHelpers(t *testing.T) {
	tests := map[string]decision.Role{
		"rota": decision.RoleRouter, "frustracao": decision.RoleRouter, "extrai_email": decision.RoleExtractor,
		"confirma_email": decision.RoleVerifier, "texto_preserva_fatos": decision.RoleVerifier,
	}
	for k, want := range tests {
		if got := decision.RoleOf(k); got != want {
			t.Errorf("RoleOf(%s) = %s", k, got)
		}
	}
	split := decision.SplitByRole(map[string]decision.Question{"rota": {}, "extrai_a": {}, "confirma_a": {}})
	if len(split) != 3 {
		t.Fatalf("split = %v", split)
	}
	q := decision.VerifyQuestion(decision.FieldSpec{Describe: "e-mail"}, "a@b.c")
	if q.Kind != decision.KindNoul || !strings.Contains(q.Instructions, "a@b.c") {
		t.Fatal("VerifyQuestion")
	}
	for _, k := range []decision.Kind{decision.KindNoul, decision.KindChoice, decision.KindScore, decision.KindExtract, decision.Kind(99)} {
		if k.String() == "" {
			t.Fatal("Kind.String")
		}
	}
}
