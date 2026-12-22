package form

import (
	"github.com/np-d/gobotlib/decision"
)

type fieldConfig struct {
	info       FieldInfo
	validators []any
}

// FieldOption configura um campo.
type FieldOption interface{ applyField(*fieldConfig) }

type optFunc func(*fieldConfig)

func (f optFunc) applyField(c *fieldConfig) { f(c) }

// Ask define a chave da pergunta do campo no catálogo (obrigatória).
func Ask(key string) FieldOption { return optFunc(func(c *fieldConfig) { c.info.Ask = key }) }

// Describe descreve o campo para a camada de decisão. É obrigatória nos campos
// usados por ela: dela saem as instruções das perguntas, já que o ID não chega
// ao modelo.
func Describe(text string) FieldOption {
	return optFunc(func(c *fieldConfig) { c.info.Describe = text })
}

// Label define o rótulo do campo no resumo de confirmação.
func Label(label string) FieldOption { return optFunc(func(c *fieldConfig) { c.info.Label = label }) }

// ExtractAs define o tipo de extração do campo. O padrão segue o tipo do campo.
func ExtractAs(k decision.ExtractKind) FieldOption {
	return optFunc(func(c *fieldConfig) { c.info.Extract.Kind = k })
}

// Bands declara as faixas do campo (perguntas extrai_ e confirma_). É
// obrigatória nos campos usados pela camada de decisão: não há faixa padrão.
func Bands(b decision.Bands) FieldOption {
	return optFunc(func(c *fieldConfig) { c.info.Bands, c.info.HasBands = b, true })
}

// Verify define a política do verificador do campo (padrão VerifyAlways).
func Verify(p VerifyPolicy) FieldOption { return optFunc(func(c *fieldConfig) { c.info.Verify = p }) }

// Interpreted marca o campo para ser conduzido pelo interpretador (híbrido).
func Interpreted() FieldOption {
	return optFunc(func(c *fieldConfig) { c.info.Step = StepInterpreted })
}

// Programmed marca o campo para ser conduzido pelo motor programado (híbrido).
// O campo não é usado pela camada de decisão e dispensa Describe e Bands.
func Programmed() FieldOption {
	return optFunc(func(c *fieldConfig) { c.info.Step = StepProgrammed })
}

// Optional torna o campo opcional: ele não bloqueia a confirmação.
func Optional() FieldOption { return optFunc(func(c *fieldConfig) { c.info.Optional = true }) }

// Choices define as opções de um campo OneOf. O ID é o valor gravado.
func Choices(options ...decision.Option) FieldOption {
	return optFunc(func(c *fieldConfig) { c.info.Options = append(c.info.Options, options...) })
}

// Validate acrescenta um validador ao campo. Ele recebe o valor já convertido
// para o tipo do campo e devolve o valor normalizado (ex.: CPF só com dígitos)
// ou um erro. Use *ValidationError para indicar a chave de mensagem.
func Validate[V any](fn func(V) (V, error)) FieldOption {
	return optFunc(func(c *fieldConfig) { c.validators = append(c.validators, fn) })
}
