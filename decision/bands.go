package decision

import "fmt"

// Band é a faixa de confiança de uma resposta.
type Band int

// Faixas.
const (
	// BandAct: age automaticamente.
	BandAct Band = iota
	// BandConfirm: age como provisório e pede confirmação ao usuário.
	BandConfirm
	// BandReject: não age; pergunta de novo, usa o fallback ou chama um humano.
	BandReject
)

// String devolve o nome da faixa.
func (b Band) String() string {
	switch b {
	case BandAct:
		return "act"
	case BandConfirm:
		return "confirm"
	}
	return "reject"
}

// Worse devolve a faixa mais conservadora entre b e o.
func (b Band) Worse(o Band) Band {
	if o > b {
		return o
	}
	return b
}

// Bands são os limiares de uma pergunta. Não existe faixa padrão global:
// elas são declaradas por campo (form.Bands) e por fluxo (flow.WithDecisionBands).
type Bands struct {
	Act    float64 // >= Act => BandAct
	Reject float64 // < Reject => BandReject; entre os dois => BandConfirm
}

// Validate confere 0 <= Reject <= Act <= 1.
func (b Bands) Validate() error {
	if b.Reject < 0 || b.Act > 1 || b.Reject > b.Act {
		return fmt.Errorf("faixas inválidas (act=%v reject=%v): é preciso 0 <= reject <= act <= 1", b.Act, b.Reject)
	}
	return nil
}

// IsZero informa se as faixas não foram declaradas.
func (b Bands) IsZero() bool { return b == Bands{} }

// Classify devolve a faixa de uma confiança.
func (b Bands) Classify(conf float64) Band {
	switch {
	case conf >= b.Act:
		return BandAct
	case conf < b.Reject:
		return BandReject
	}
	return BandConfirm
}

// EvalNoul avalia uma resposta Noul. yes indica o lado escolhido (P >= 0,5);
// a confiança é P para o "sim" e 1-P para o "não". Recusa é sempre BandReject.
func EvalNoul(a Answer, b Bands) (yes bool, band Band) {
	if a.Refused || a.Kind != KindNoul || a.P < 0 || a.P > 1 {
		return false, BandReject
	}
	if a.P >= 0.5 {
		return true, b.Classify(a.P)
	}
	return false, b.Classify(1 - a.P)
}

// EvalChoice avalia uma resposta Choice. A confiança é a probabilidade da
// opção escolhida; quando Confidence está presente, ambas precisam passar
// (vale a pior). Sem nenhuma das duas, a resposta é BandReject.
func EvalChoice(a Answer, b Bands) (choice string, band Band) {
	if a.Refused || a.Kind != KindChoice || a.Choice == "" {
		return "", BandReject
	}
	return a.Choice, evalConfidence(a, b, probOf(a, a.Choice))
}

// EvalScore avalia uma resposta Score. O nível é o mais próximo de a.Score
// (índice arredondado dentro de levels); a confiança segue a regra do Choice.
func EvalScore(a Answer, levels []string, b Bands) (level string, band Band) {
	if a.Refused || a.Kind != KindScore || len(levels) == 0 {
		return "", BandReject
	}
	i := int(a.Score + 0.5)
	if i < 0 {
		i = 0
	}
	if i >= len(levels) {
		i = len(levels) - 1
	}
	return levels[i], evalConfidence(a, b, probOf(a, levels[i]))
}

// EvalExtract avalia uma extração: confiança = 1 - PNull e Confidence quando
// presentes (vale a pior). Sem nenhuma das duas, o valor vai para BandConfirm
// (nunca age sozinho). Sem valor ou recusada, BandReject. A avaliação é só o
// primeiro passo: o chamador ainda aplica validadores e ancoragem.
func EvalExtract(a Answer, b Bands) (value string, band Band) {
	if a.Refused || a.Kind != KindExtract || a.Value == nil || *a.Value == "" {
		return "", BandReject
	}
	conf, known := 1.0, false
	if a.PNull != nil {
		conf, known = 1-*a.PNull, true
	}
	if a.Confidence != nil {
		known = true
		if *a.Confidence < conf {
			conf = *a.Confidence
		}
	}
	if !known {
		return *a.Value, BandConfirm
	}
	return *a.Value, b.Classify(conf)
}

func probOf(a Answer, id string) float64 {
	if p, ok := a.Probabilities[id]; ok {
		return p
	}
	return -1
}

func evalConfidence(a Answer, b Bands, prob float64) Band {
	conf, known := 1.0, false
	if prob >= 0 {
		conf, known = prob, true
	}
	if a.Confidence != nil {
		known = true
		if *a.Confidence < conf {
			conf = *a.Confidence
		}
	}
	if !known {
		return BandReject
	}
	return b.Classify(conf)
}
