// Package form define formulários tipados e conversacionais (seção 11.1).
//
// A definição é genérica na struct de destino e o rascunho é essa struct
// durante a coleta. Cada campo declara um acessor tipado, sem reflection. Um
// valor só entra na struct depois de: parse → validadores → acessor.
// Os motores manipulam o rascunho pela interface não genérica Form.
package form

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/internal/domain"
)

// VerifyPolicy define quando o verificador independente confere um valor novo.
type VerifyPolicy int

// Políticas de verificação (seção 12.7).
const (
	// VerifyAlways: todo valor novo passa pelo verificador (padrão).
	VerifyAlways VerifyPolicy = iota
	// VerifySkipOnAct: pula o verificador quando a extração já está em BandAct.
	VerifySkipOnAct
	// VerifyNever: nunca chama o verificador; validadores e ancoragem continuam.
	VerifyNever
)

// StepMode declara qual motor deve conduzir um campo no motor híbrido.
type StepMode int

// Modos por etapa.
const (
	// StepDefault: sem preferência.
	StepDefault StepMode = iota
	// StepInterpreted: o campo é conduzido pelo interpretador.
	StepInterpreted
	// StepProgrammed: o campo é conduzido pelo motor programado e não é
	// usado pela camada de decisão.
	StepProgrammed
)

// Kind é o tipo do valor de um campo.
type Kind int

// Tipos de campo.
const (
	KindString Kind = iota
	KindInt
	KindFloat
	KindBool
	KindDate
	KindTime
	KindDuration
	KindOneOf
)

// TimeOfDay é uma hora do dia, usada pelos campos do tipo Time.
type TimeOfDay struct {
	Hour   int `json:"hour"`
	Minute int `json:"minute"`
}

// FieldInfo descreve um campo de forma não genérica.
type FieldInfo struct {
	Name     string
	Label    string
	Kind     Kind
	Ask      string // chave da pergunta no catálogo
	Describe string // descrição para a camada de decisão
	Extract  decision.ExtractSpec
	Bands    decision.Bands
	HasBands bool
	Verify   VerifyPolicy
	Step     StepMode
	Options  []decision.Option
	Optional bool
}

// UsedByDecisions informa se o campo é usado pela camada de decisão.
func (f FieldInfo) UsedByDecisions() bool { return f.Step != StepProgrammed }

// SummaryLine é uma linha do resumo de confirmação.
type SummaryLine struct{ Label, Value string }

// Form é a visão não genérica de uma definição, usada por Session e motores.
type Form interface {
	// Name devolve o nome do form.
	Name() string
	// Fields devolve os campos na ordem de coleta.
	Fields() []FieldInfo
	// Field devolve um campo pelo nome.
	Field(name string) (FieldInfo, bool)
	// ConfirmKey devolve a chave da mensagem de confirmação.
	ConfirmKey() string
	// Validate confere a definição (erros de construção aparecem aqui).
	Validate() error
	// NewDraft devolve o rascunho vazio, serializado.
	NewDraft() json.RawMessage
	// SetField aplica parse → validadores → acessor. Em caso de erro, o rascunho
	// original não é alterado. Devolve o novo rascunho e o valor normalizado
	// para exibição.
	SetField(draft json.RawMessage, name, input string) (json.RawMessage, string, error)
	// ClearField volta o campo ao valor zero.
	ClearField(draft json.RawMessage, name string) (json.RawMessage, error)
	// FieldValue devolve o valor do campo para exibição.
	FieldValue(draft json.RawMessage, name string) (string, error)
	// MissingFields devolve os campos obrigatórios ainda não preenchidos, em ordem.
	MissingFields(filled []string) []string
	// Complete valida o rascunho como um todo e devolve a struct tipada (valor T).
	Complete(draft json.RawMessage, filled []string) (any, error)
	// Summary devolve as linhas do resumo dos campos preenchidos.
	Summary(draft json.RawMessage, filled []string) ([]SummaryLine, error)
	// DecisionFields devolve os campos usados pela camada de decisão.
	DecisionFields() []decision.FieldSpec
}

// ValidationError é o erro de um valor recusado; Key é a chave da mensagem do
// catálogo (ex.: "error.email_invalid").
type ValidationError struct {
	Field string
	Key   string
	Msg   string
}

// Error implementa error.
func (e *ValidationError) Error() string {
	if e.Field == "" {
		return e.Msg
	}
	return fmt.Sprintf("campo %s: %s", e.Field, e.Msg)
}

// NewValidationError cria um erro de validação com chave de catálogo.
func NewValidationError(key, msg string) *ValidationError {
	return &ValidationError{Key: key, Msg: msg}
}

// ErrorKey devolve a chave de catálogo de um erro de validação, ou a chave
// genérica "error.invalid_value".
func ErrorKey(err error) string {
	var ve *ValidationError
	if errors.As(err, &ve) && ve.Key != "" {
		return ve.Key
	}
	return "error.invalid_value"
}

// Item é um elemento da definição: um campo (String, Int...), Confirm ou Check.
type Item interface{ apply(def any) error }

// fieldImpl é a implementação não genérica de um campo tipado.
type fieldImpl interface {
	info() FieldInfo
	set(root any, input string) (string, error)
	display(root any) string
	clear(root any)
	revalidate(root any) error
}

// Definition é a definição de um form genérica na struct de destino T.
type Definition[T any] struct {
	name       string
	fields     []fieldImpl
	byName     map[string]fieldImpl
	confirmKey string
	checks     []func(*T) error
	errs       []error
}

// New cria a definição. Erros de construção (campo duplicado, sem Ask, faixas
// inválidas) são guardados e devolvidos por Validate, que o Bot.New chama.
func New[T any](name string, items ...Item) *Definition[T] {
	d := &Definition[T]{name: name, byName: map[string]fieldImpl{}, confirmKey: "confirm.summary"}
	if strings.TrimSpace(name) == "" {
		d.errs = append(d.errs, errors.New("form sem nome"))
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		if err := it.apply(d); err != nil {
			d.errs = append(d.errs, err)
		}
	}
	for _, f := range d.fields {
		i := f.info()
		if i.Ask == "" {
			d.errs = append(d.errs, fmt.Errorf("campo %q sem form.Ask", i.Name))
		}
		if i.HasBands {
			if err := i.Bands.Validate(); err != nil {
				d.errs = append(d.errs, fmt.Errorf("campo %q: %w", i.Name, err))
			}
		}
	}
	if len(d.fields) == 0 {
		d.errs = append(d.errs, errors.New("form sem campos"))
	}
	return d
}

type confirmItem struct{ key string }

// Confirm define a chave da mensagem de confirmação (resumo, sempre Locked).
func Confirm(key string) Item { return confirmItem{key} }

func (c confirmItem) apply(def any) error {
	d, ok := def.(interface{ setConfirm(string) })
	if !ok {
		return errors.New("form.Confirm aplicado a algo que não é um form")
	}
	d.setConfirm(c.key)
	return nil
}

func (d *Definition[T]) setConfirm(k string) { d.confirmKey = k }

type checkItem[T any] struct{ fn func(*T) error }

// Check acrescenta uma validação da struct inteira, executada na confirmação.
func Check[T any](fn func(*T) error) Item { return checkItem[T]{fn} }

func (c checkItem[T]) apply(def any) error {
	d, ok := def.(*Definition[T])
	if !ok {
		return errors.New("form.Check com tipo diferente do form")
	}
	d.checks = append(d.checks, c.fn)
	return nil
}

func (d *Definition[T]) add(f fieldImpl) error {
	n := f.info().Name
	if n == "" {
		return errors.New("campo sem nome")
	}
	if _, dup := d.byName[n]; dup {
		return fmt.Errorf("campo %q duplicado", n)
	}
	d.fields = append(d.fields, f)
	d.byName[n] = f
	return nil
}

// Name implementa Form.
func (d *Definition[T]) Name() string { return d.name }

// ConfirmKey implementa Form.
func (d *Definition[T]) ConfirmKey() string { return d.confirmKey }

// Validate implementa Form.
func (d *Definition[T]) Validate() error {
	if len(d.errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: form %q: %w", domain.ErrInvalidConfig, d.name, errors.Join(d.errs...))
}

// Fields implementa Form.
func (d *Definition[T]) Fields() []FieldInfo {
	out := make([]FieldInfo, len(d.fields))
	for i, f := range d.fields {
		out[i] = f.info()
	}
	return out
}

// Field implementa Form.
func (d *Definition[T]) Field(name string) (FieldInfo, bool) {
	f, ok := d.byName[name]
	if !ok {
		return FieldInfo{}, false
	}
	return f.info(), true
}

// NewDraft implementa Form.
func (d *Definition[T]) NewDraft() json.RawMessage {
	b, _ := json.Marshal(new(T))
	return b
}

func (d *Definition[T]) load(draft json.RawMessage) (*T, error) {
	t := new(T)
	if len(draft) == 0 {
		return t, nil
	}
	if err := json.Unmarshal(draft, t); err != nil {
		return nil, fmt.Errorf("%w: %w", domain.ErrInvalidDraft, err)
	}
	return t, nil
}

// SetField implementa Form.
func (d *Definition[T]) SetField(draft json.RawMessage, name, input string) (json.RawMessage, string, error) {
	f, ok := d.byName[name]
	if !ok {
		return draft, "", fmt.Errorf("%w: campo %q inexistente", domain.ErrInvalidConfig, name)
	}
	t, err := d.load(draft)
	if err != nil {
		return draft, "", err
	}
	shown, err := f.set(t, input)
	if err != nil {
		return draft, "", err
	}
	out, err := json.Marshal(t)
	if err != nil {
		return draft, "", err
	}
	return out, shown, nil
}

// ClearField implementa Form.
func (d *Definition[T]) ClearField(draft json.RawMessage, name string) (json.RawMessage, error) {
	f, ok := d.byName[name]
	if !ok {
		return draft, fmt.Errorf("%w: campo %q inexistente", domain.ErrInvalidConfig, name)
	}
	t, err := d.load(draft)
	if err != nil {
		return draft, err
	}
	f.clear(t)
	return json.Marshal(t)
}

// FieldValue implementa Form.
func (d *Definition[T]) FieldValue(draft json.RawMessage, name string) (string, error) {
	f, ok := d.byName[name]
	if !ok {
		return "", fmt.Errorf("%w: campo %q inexistente", domain.ErrInvalidConfig, name)
	}
	t, err := d.load(draft)
	if err != nil {
		return "", err
	}
	return f.display(t), nil
}

// MissingFields implementa Form.
func (d *Definition[T]) MissingFields(filled []string) []string {
	var out []string
	for _, f := range d.fields {
		i := f.info()
		if !i.Optional && !slices.Contains(filled, i.Name) {
			out = append(out, i.Name)
		}
	}
	return out
}

// Complete implementa Form.
func (d *Definition[T]) Complete(draft json.RawMessage, filled []string) (any, error) {
	if m := d.MissingFields(filled); len(m) > 0 {
		return nil, fmt.Errorf("%w: faltam campos %v", domain.ErrInvalidDraft, m)
	}
	t, err := d.load(draft)
	if err != nil {
		return nil, err
	}
	for _, f := range d.fields {
		if !slices.Contains(filled, f.info().Name) {
			continue
		}
		if err := f.revalidate(t); err != nil {
			return nil, fmt.Errorf("%w: %w", domain.ErrInvalidDraft, err)
		}
	}
	for _, c := range d.checks {
		if err := c(t); err != nil {
			return nil, fmt.Errorf("%w: %w", domain.ErrInvalidDraft, err)
		}
	}
	return *t, nil
}

// Summary implementa Form.
func (d *Definition[T]) Summary(draft json.RawMessage, filled []string) ([]SummaryLine, error) {
	t, err := d.load(draft)
	if err != nil {
		return nil, err
	}
	var out []SummaryLine
	for _, f := range d.fields {
		i := f.info()
		if slices.Contains(filled, i.Name) {
			out = append(out, SummaryLine{Label: i.Label, Value: f.display(t)})
		}
	}
	return out, nil
}

// DecisionFields implementa Form e decision.FormSpec.
func (d *Definition[T]) DecisionFields() []decision.FieldSpec {
	var out []decision.FieldSpec
	for _, f := range d.fields {
		i := f.info()
		if !i.UsedByDecisions() {
			continue
		}
		out = append(out, decision.FieldSpec{Name: i.Name, Describe: i.Describe, Extract: i.Extract, Options: i.Options, Bands: i.Bands})
	}
	return out
}

var _ Form = (*Definition[struct{}])(nil)
var _ decision.FormSpec = (*Definition[struct{}])(nil)
