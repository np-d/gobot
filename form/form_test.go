package form_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/form/validate"
	"github.com/np-d/gobotlib/internal/domain"
)

type Cadastro struct {
	Nome     string
	Email    string
	CPF      string
	Idade    int
	Altura   float64
	Aceite   bool
	Nasc     time.Time
	Hora     form.TimeOfDay
	Duracao  time.Duration
	Plano    string
	Opcional string
}

var bands = decision.Bands{Act: 0.9, Reject: 0.6}

func newForm() *form.Definition[Cadastro] {
	return form.New[Cadastro]("cadastro",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome }, form.Ask("ask.nome"), form.Describe("nome"), form.Bands(bands), form.Label("Nome")),
		form.String("email", func(c *Cadastro) *string { return &c.Email }, form.Ask("ask.email"), form.Validate(validate.Email), form.Bands(bands), form.Verify(form.VerifySkipOnAct), form.Interpreted()),
		form.String("cpf", func(c *Cadastro) *string { return &c.CPF }, form.Ask("ask.cpf"), form.Validate(validate.CPF), form.Programmed()),
		form.Int("idade", func(c *Cadastro) *int { return &c.Idade }, form.Ask("ask.idade"), form.Validate(validate.Range(0, 120))),
		form.Float("altura", func(c *Cadastro) *float64 { return &c.Altura }, form.Ask("ask.altura")),
		form.Bool("aceite", func(c *Cadastro) *bool { return &c.Aceite }, form.Ask("ask.aceite")),
		form.Date("nasc", func(c *Cadastro) *time.Time { return &c.Nasc }, form.Ask("ask.nasc")),
		form.Time("hora", func(c *Cadastro) *form.TimeOfDay { return &c.Hora }, form.Ask("ask.hora")),
		form.Duration("duracao", func(c *Cadastro) *time.Duration { return &c.Duracao }, form.Ask("ask.dur")),
		form.OneOf("plano", func(c *Cadastro) *string { return &c.Plano }, form.Ask("ask.plano"),
			form.Choices(decision.Option{ID: "basico", Description: "Básico"}, decision.Option{ID: "pro", Description: "Profissional"})),
		form.String("opcional", func(c *Cadastro) *string { return &c.Opcional }, form.Ask("ask.opc"), form.Optional()),
		form.Confirm("confirm.custom"),
	)
}

func TestDefinitionValid(t *testing.T) {
	f := newForm()
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
	if f.Name() != "cadastro" || f.ConfirmKey() != "confirm.custom" || len(f.Fields()) != 11 {
		t.Fatalf("definição inesperada: %v", f.Fields())
	}
	if _, ok := f.Field("nada"); ok {
		t.Fatal("campo inexistente")
	}
	fi, _ := f.Field("email")
	if !fi.HasBands || fi.Verify != form.VerifySkipOnAct || fi.Step != form.StepInterpreted || fi.Label != "Email" {
		t.Fatalf("info = %+v", fi)
	}
}

func TestSetFieldAllKinds(t *testing.T) {
	f := newForm()
	tests := []struct{ field, in, shown string }{
		{"nome", "  Maria  ", "Maria"},
		{"email", "MARIA@Ex.com", "maria@ex.com"},
		{"cpf", "529.982.247-25", "52998224725"},
		{"idade", "30", "30"},
		{"altura", "1,75", "1.75"},
		{"aceite", "Sim", "sim"},
		{"aceite", "não", "não"},
		{"nasc", "10/03/1990", "10/03/1990"},
		{"nasc", "1990-03-10", "10/03/1990"},
		{"hora", "14h30", "14:30"},
		{"hora", "9", "09:00"},
		{"duracao", "1h30", "1h30m0s"},
		{"duracao", "90 minutos", "1h30m0s"},
		{"duracao", "2 horas e 15 min", "2h15m0s"},
		{"plano", "profissional", "Profissional"},
		{"plano", "basico", "Básico"},
	}
	draft := f.NewDraft()
	for _, tc := range tests {
		d, shown, err := f.SetField(draft, tc.field, tc.in)
		if err != nil {
			t.Fatalf("%s %q: %v", tc.field, tc.in, err)
		}
		if shown != tc.shown {
			t.Errorf("%s %q: shown = %q, want %q", tc.field, tc.in, shown, tc.shown)
		}
		got, err := f.FieldValue(d, tc.field)
		if err != nil || got != tc.shown {
			t.Errorf("FieldValue %s = %q, %v", tc.field, got, err)
		}
		draft = d
	}
}

func TestInvalidInputDoesNotChangeDraft(t *testing.T) {
	f := newForm()
	draft, _, err := f.SetField(f.NewDraft(), "email", "maria@ex.com")
	if err != nil {
		t.Fatal(err)
	}
	before := string(draft)
	tests := []struct{ field, in, key string }{
		{"email", "not-an-email", "error.email_invalid"},
		{"cpf", "111.111.111-11", "error.cpf_invalid"},
		{"cpf", "12345678900", "error.cpf_invalid"},
		{"cpf", "abc", "error.cpf_invalid"},
		{"idade", "x", "error.invalid_int"},
		{"idade", "200", "error.out_of_range"},
		{"altura", "x", "error.invalid_number"},
		{"aceite", "talvez", "error.invalid_bool"},
		{"nasc", "32/13/2020", "error.invalid_date"},
		{"hora", "25:00", "error.invalid_time"},
		{"hora", "abc", "error.invalid_time"},
		{"duracao", "abc", "error.invalid_duration"},
		{"duracao", "0 min", "error.invalid_duration"},
		{"plano", "gold", "error.invalid_option"},
		{"nome", "   ", "error.empty"},
	}
	for _, tc := range tests {
		d, _, err := f.SetField(draft, tc.field, tc.in)
		if err == nil {
			t.Errorf("%s %q: esperava erro", tc.field, tc.in)
			continue
		}
		if form.ErrorKey(err) != tc.key {
			t.Errorf("%s %q: key = %q, want %q", tc.field, tc.in, form.ErrorKey(err), tc.key)
		}
		if string(d) != before {
			t.Errorf("%s %q: rascunho alterado", tc.field, tc.in)
		}
	}
	if _, _, err := f.SetField(draft, "nada", "x"); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("campo inexistente: %v", err)
	}
	if _, _, err := f.SetField(json.RawMessage(`{`), "nome", "x"); !errors.Is(err, domain.ErrInvalidDraft) {
		t.Fatalf("rascunho corrompido: %v", err)
	}
}

func TestMissingCompleteSummary(t *testing.T) {
	f := newForm()
	draft := f.NewDraft()
	var filled []string
	set := func(name, in string) {
		var err error
		draft, _, err = f.SetField(draft, name, in)
		if err != nil {
			t.Fatal(err)
		}
		filled = append(filled, name)
	}
	if got := f.MissingFields(filled); len(got) != 10 {
		t.Fatalf("faltantes = %v (opcional não conta)", got)
	}
	if _, err := f.Complete(draft, filled); !errors.Is(err, domain.ErrInvalidDraft) {
		t.Fatalf("Complete incompleto: %v", err)
	}
	set("nome", "Maria")
	set("email", "maria@ex.com")
	set("cpf", "52998224725")
	set("idade", "30")
	set("altura", "1.70")
	set("aceite", "sim")
	set("nasc", "10/03/1990")
	set("hora", "10:00")
	set("duracao", "1h")
	set("plano", "pro")
	if got := f.MissingFields(filled); len(got) != 0 {
		t.Fatalf("faltantes = %v", got)
	}
	v, err := f.Complete(draft, filled)
	if err != nil {
		t.Fatal(err)
	}
	c := v.(Cadastro)
	if c.Nome != "Maria" || c.CPF != "52998224725" || c.Idade != 30 || c.Plano != "pro" {
		t.Fatalf("struct = %+v", c)
	}
	lines, err := f.Summary(draft, filled)
	if err != nil || len(lines) != 10 || lines[0].Label != "Nome" || lines[0].Value != "Maria" {
		t.Fatalf("summary = %v, %v", lines, err)
	}
	// Rascunho adulterado: revalida na confirmação.
	bad := strings.Replace(string(draft), "maria@ex.com", "nao-e-email", 1)
	if _, err := f.Complete(json.RawMessage(bad), filled); !errors.Is(err, domain.ErrInvalidDraft) {
		t.Fatalf("Complete deveria revalidar: %v", err)
	}
	// Limpar campo.
	draft, err = f.ClearField(draft, "nome")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := f.FieldValue(draft, "nome"); v != "" {
		t.Fatalf("nome = %q", v)
	}
	if _, err := f.ClearField(draft, "nada"); err == nil {
		t.Fatal("esperava erro")
	}
	if _, err := f.FieldValue(draft, "nada"); err == nil {
		t.Fatal("esperava erro")
	}
	if _, err := f.Summary(json.RawMessage(`{`), nil); err == nil {
		t.Fatal("esperava erro")
	}
}

func TestSessionSerializationPreservesValues(t *testing.T) {
	f := newForm()
	draft, _, _ := f.SetField(f.NewDraft(), "nome", "Maria")
	s := domain.Session{Draft: draft, FilledFields: []string{"nome"}}
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var back domain.Session
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	v, err := f.FieldValue(back.Draft, "nome")
	if err != nil || v != "Maria" || !back.IsFilled("nome") {
		t.Fatalf("v=%q err=%v filled=%v", v, err, back.FilledFields)
	}
}

func TestDecisionFieldsSkipProgrammed(t *testing.T) {
	f := newForm()
	for _, df := range f.DecisionFields() {
		if df.Name == "cpf" {
			t.Fatal("campo Programmed não deve ir à camada de decisão")
		}
	}
	var plano decision.FieldSpec
	for _, df := range f.DecisionFields() {
		if df.Name == "plano" {
			plano = df
		}
	}
	if len(plano.Options) != 2 {
		t.Fatalf("plano = %+v", plano)
	}
}

func TestDefinitionErrors(t *testing.T) {
	str := func(c *Cadastro) *string { return &c.Nome }
	tests := []struct {
		name string
		f    *form.Definition[Cadastro]
	}{
		{"sem nome", form.New[Cadastro]("", form.String("a", str, form.Ask("x")))},
		{"sem campos", form.New[Cadastro]("f")},
		{"sem ask", form.New[Cadastro]("f", form.String("a", str))},
		{"duplicado", form.New[Cadastro]("f", form.String("a", str, form.Ask("x")), form.String("a", str, form.Ask("x")))},
		{"sem acessor", form.New[Cadastro]("f", form.String[Cadastro]("a", nil, form.Ask("x")))},
		{"faixas inválidas", form.New[Cadastro]("f", form.String("a", str, form.Ask("x"), form.Bands(decision.Bands{Act: 0.5, Reject: 0.9})))},
		{"validador de outro tipo", form.New[Cadastro]("f", form.String("a", str, form.Ask("x"), form.Validate(validate.Range(1, 2))))},
		{"oneof sem opções", form.New[Cadastro]("f", form.OneOf("a", str, form.Ask("x")))},
		{"campo de outro form", form.New[Cadastro]("f", form.String("a", func(o *struct{ X string }) *string { return &o.X }, form.Ask("x")))},
		{"check de outro form", form.New[Cadastro]("f", form.String("a", str, form.Ask("x")), form.Check(func(*struct{}) error { return nil }))},
		{"campo sem nome", form.New[Cadastro]("f", form.String("", str, form.Ask("x")))},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.f.Validate(); !errors.Is(err, domain.ErrInvalidConfig) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	f := form.New[Cadastro]("f", form.String("a", str, form.Ask("x")), nil)
	if err := f.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCheckRunsOnComplete(t *testing.T) {
	f := form.New[Cadastro]("f",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome }, form.Ask("x")),
		form.Check(func(c *Cadastro) error {
			if c.Nome == "proibido" {
				return errors.New("nome proibido")
			}
			return nil
		}))
	d, _, _ := f.SetField(f.NewDraft(), "nome", "proibido")
	if _, err := f.Complete(d, []string{"nome"}); !errors.Is(err, domain.ErrInvalidDraft) {
		t.Fatalf("err = %v", err)
	}
}

func TestValidationErrorHelpers(t *testing.T) {
	e := &form.ValidationError{Field: "x", Msg: "ruim"}
	if !strings.Contains(e.Error(), "x") || (&form.ValidationError{Msg: "m"}).Error() != "m" {
		t.Fatal(e.Error())
	}
	if form.ErrorKey(errors.New("x")) != "error.invalid_value" {
		t.Fatal("chave genérica")
	}
	plain := form.New[Cadastro]("f", form.String("a", func(c *Cadastro) *string { return &c.Nome }, form.Ask("x"),
		form.Validate(func(s string) (string, error) { return s, errors.New("falhou") })))
	_, _, err := plain.SetField(plain.NewDraft(), "a", "v")
	if form.ErrorKey(err) != "error.invalid_value" {
		t.Fatalf("err = %v", err)
	}
}

func TestAnchor(t *testing.T) {
	tests := []struct {
		name  string
		kind  decision.ExtractKind
		value string
		text  string
		span  *decision.Span
		want  bool
	}{
		{"substring", decision.ExtractText, "Maria", "oi, sou a maria aqui", nil, true},
		{"ausente", decision.ExtractText, "João", "oi, sou a maria", nil, false},
		{"digitos", decision.ExtractNumber, "52998224725", "meu cpf é 529.982.247-25", nil, true},
		{"valor vazio", decision.ExtractText, " ", "x", nil, false},
		{"span ok", decision.ExtractText, "maria@ex.com", "email: maria@ex.com", &decision.Span{Text: "maria@ex.com"}, true},
		{"span por offsets", decision.ExtractText, "maria", "sou maria", &decision.Span{Start: 4, End: 9}, true},
		{"span inexistente", decision.ExtractText, "maria", "sou ana", &decision.Span{Text: "maria"}, false},
		{"span não corresponde", decision.ExtractText, "joão", "sou maria", &decision.Span{Text: "maria"}, false},
		{"span vazio", decision.ExtractText, "x", "x", &decision.Span{}, false},
		{"data por grupos", decision.ExtractDate, "2026-03-10", "nasci dia 10 de março", nil, true},
		{"data sem grupos", decision.ExtractDate, "2026-03-10", "nasci em março", nil, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := form.Anchor(tc.kind, tc.value, tc.text, tc.span); got != tc.want {
				t.Fatalf("Anchor = %v, want %v", got, tc.want)
			}
		})
	}
}
