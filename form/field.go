package form

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/np-d/gobotlib/decision"
)

type field[T, V any] struct {
	meta       FieldInfo
	get        func(*T) *V
	parse      func(FieldInfo, string) (V, error)
	format     func(FieldInfo, V) string
	validators []func(V) (V, error)
}

func (f *field[T, V]) info() FieldInfo { return f.meta }

func (f *field[T, V]) run(v V) (V, error) {
	for _, val := range f.validators {
		out, err := val(v)
		if err != nil {
			var ve *ValidationError
			if errors.As(err, &ve) {
				c := *ve
				c.Field = f.meta.Name
				return v, &c
			}
			return v, &ValidationError{Field: f.meta.Name, Key: "error.invalid_value", Msg: err.Error()}
		}
		v = out
	}
	return v, nil
}

func (f *field[T, V]) set(root any, input string) (string, error) {
	v, err := f.parse(f.meta, input)
	if err != nil {
		var ve *ValidationError
		if errors.As(err, &ve) {
			c := *ve
			c.Field = f.meta.Name
			return "", &c
		}
		return "", &ValidationError{Field: f.meta.Name, Key: "error.invalid_value", Msg: err.Error()}
	}
	v, err = f.run(v)
	if err != nil {
		return "", err
	}
	*f.get(root.(*T)) = v
	return f.format(f.meta, v), nil
}

func (f *field[T, V]) display(root any) string { return f.format(f.meta, *f.get(root.(*T))) }

func (f *field[T, V]) clear(root any) {
	var zero V
	*f.get(root.(*T)) = zero
}

func (f *field[T, V]) revalidate(root any) error {
	_, err := f.run(*f.get(root.(*T)))
	return err
}

type fieldItem[T any] struct {
	impl fieldImpl
	err  error
}

func (i fieldItem[T]) apply(def any) error {
	if i.err != nil {
		return i.err
	}
	d, ok := def.(*Definition[T])
	if !ok {
		return fmt.Errorf("campo %q declarado para outro tipo de form", i.impl.info().Name)
	}
	return d.add(i.impl)
}

func build[T, V any](name string, kind Kind, get func(*T) *V, parse func(FieldInfo, string) (V, error), format func(FieldInfo, V) string, opts []FieldOption) Item {
	cfg := &fieldConfig{info: FieldInfo{Name: name, Kind: kind, Label: label(name)}}
	switch kind {
	case KindInt, KindFloat:
		cfg.info.Extract.Kind = decision.ExtractNumber
	case KindDate:
		cfg.info.Extract.Kind = decision.ExtractDate
	case KindTime:
		cfg.info.Extract.Kind = decision.ExtractTime
	case KindDuration:
		cfg.info.Extract.Kind = decision.ExtractDuration
	}
	for _, o := range opts {
		o.applyField(cfg)
	}
	f := &field[T, V]{meta: cfg.info, get: get, parse: parse, format: format}
	var err error
	if get == nil {
		err = fmt.Errorf("campo %q sem acessor", name)
	}
	for _, raw := range cfg.validators {
		fn, ok := raw.(func(V) (V, error))
		if !ok {
			err = errors.Join(err, fmt.Errorf("campo %q: validador com tipo incompatível (%T)", name, raw))
			continue
		}
		f.validators = append(f.validators, fn)
	}
	if kind == KindOneOf && len(cfg.info.Options) == 0 {
		err = errors.Join(err, fmt.Errorf("campo %q: OneOf sem form.Choices", name))
	}
	return fieldItem[T]{impl: f, err: err}
}

func label(name string) string {
	if name == "" {
		return ""
	}
	return strings.ToUpper(name[:1]) + name[1:]
}

// String declara um campo de texto.
func String[T any](name string, get func(*T) *string, opts ...FieldOption) Item {
	return build(name, KindString, get, parseString, func(_ FieldInfo, v string) string { return v }, opts)
}

// Int declara um campo inteiro.
func Int[T any](name string, get func(*T) *int, opts ...FieldOption) Item {
	return build(name, KindInt, get, parseInt, func(_ FieldInfo, v int) string { return strconv.Itoa(v) }, opts)
}

// Float declara um campo decimal (aceita vírgula ou ponto).
func Float[T any](name string, get func(*T) *float64, opts ...FieldOption) Item {
	return build(name, KindFloat, get, parseFloat, func(_ FieldInfo, v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }, opts)
}

// Bool declara um campo sim/não.
func Bool[T any](name string, get func(*T) *bool, opts ...FieldOption) Item {
	return build(name, KindBool, get, parseBool, func(_ FieldInfo, v bool) string {
		if v {
			return "sim"
		}
		return "não"
	}, opts)
}

// Date declara um campo de data (aceita 2006-01-02, 02/01/2006 e variantes).
func Date[T any](name string, get func(*T) *time.Time, opts ...FieldOption) Item {
	return build(name, KindDate, get, parseDate, func(_ FieldInfo, v time.Time) string {
		if v.IsZero() {
			return ""
		}
		return v.Format("02/01/2006")
	}, opts)
}

// Time declara um campo de hora do dia (aceita 15:04, 15h30 e 15h).
func Time[T any](name string, get func(*T) *TimeOfDay, opts ...FieldOption) Item {
	return build(name, KindTime, get, parseTimeOfDay, func(_ FieldInfo, v TimeOfDay) string {
		return fmt.Sprintf("%02d:%02d", v.Hour, v.Minute)
	}, opts)
}

// Duration declara um campo de duração (aceita "1h30", "90 minutos"...).
func Duration[T any](name string, get func(*T) *time.Duration, opts ...FieldOption) Item {
	return build(name, KindDuration, get, parseDuration, func(_ FieldInfo, v time.Duration) string { return v.String() }, opts)
}

// OneOf declara um campo de opções fechadas (use form.Choices). O valor
// gravado é o ID da opção. Na camada de decisão, vira um Choice.
func OneOf[T any](name string, get func(*T) *string, opts ...FieldOption) Item {
	return build(name, KindOneOf, get, parseOneOf, func(i FieldInfo, v string) string {
		for _, o := range i.Options {
			if o.ID == v {
				if o.Description != "" {
					return o.Description
				}
				return o.ID
			}
		}
		return v
	}, opts)
}
