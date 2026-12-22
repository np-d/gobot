package gobotlibtest

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/llm"
)

// DecisionModel é o fake roteirizado de decision.DecisionModel: respostas por
// chave de pergunta. Pergunta sem regra é respondida com Refused (falha fechada).
// As regras valem para toda chamada, até serem trocadas.
type DecisionModel struct {
	failer
	mu      sync.Mutex
	rules   map[string]func(decision.Request, decision.Question) decision.Answer
	calls   []decision.Request
	blockOn bool
}

// NewDecisionModel cria o fake sem regras.
func NewDecisionModel() *DecisionModel {
	return &DecisionModel{rules: map[string]func(decision.Request, decision.Question) decision.Answer{}}
}

// Rule é a regra de uma pergunta; cada método define a resposta e devolve o fake
// para encadear: m.On("rota").Choose("duvida", 0.95).On("extrai_email").Extract(...).
type Rule struct {
	m   *DecisionModel
	key string
}

// On começa a regra da pergunta de chave key.
func (m *DecisionModel) On(key string) *Rule { return &Rule{m: m, key: key} }

func (r *Rule) set(fn func(decision.Request, decision.Question) decision.Answer) *DecisionModel {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	r.m.rules[r.key] = fn
	return r.m
}

// Choose responde um Choice com a opção e a probabilidade p (o restante é
// dividido entre as outras opções).
func (r *Rule) Choose(option string, p float64) *DecisionModel {
	return r.set(func(_ decision.Request, q decision.Question) decision.Answer { return r.answerChoose(option, p, q) })
}

// ChooseWithConfidence é como Choose, mas também informa Confidence.
func (r *Rule) ChooseWithConfidence(option string, p, confidence float64) *DecisionModel {
	return r.set(func(req decision.Request, q decision.Question) decision.Answer {
		a := r.answerChoose(option, p, q)
		a.Confidence = &confidence
		return a
	})
}

func (r *Rule) answerChoose(option string, p float64, q decision.Question) decision.Answer {
	probs := map[string]float64{option: p}
	if others := len(q.Options) - 1; others > 0 {
		for _, o := range q.Options {
			if o.ID != option {
				probs[o.ID] = (1 - p) / float64(others)
			}
		}
	}
	return decision.Answer{Kind: decision.KindChoice, Choice: option, Probabilities: probs}
}

// Noul responde um Noul com a probabilidade p do "sim".
func (r *Rule) Noul(p float64) *DecisionModel {
	return r.set(func(decision.Request, decision.Question) decision.Answer {
		return decision.Answer{Kind: decision.KindNoul, P: p}
	})
}

// Yes é Noul(p) para o "sim" com confiança p.
func (r *Rule) Yes(p float64) *DecisionModel { return r.Noul(p) }

// No é Noul(1-p): o "não" com confiança p.
func (r *Rule) No(p float64) *DecisionModel { return r.Noul(1 - p) }

// Extract responde uma extração com o valor e a confiança conf (PNull = 1-conf).
func (r *Rule) Extract(value string, conf float64) *DecisionModel {
	return r.set(func(decision.Request, decision.Question) decision.Answer {
		pn := 1 - conf
		return decision.Answer{Kind: decision.KindExtract, Value: &value, PNull: &pn}
	})
}

// ExtractWithSpan é como Extract, mas informa o trecho de origem (Span).
func (r *Rule) ExtractWithSpan(value, span string, conf float64) *DecisionModel {
	return r.set(func(decision.Request, decision.Question) decision.Answer {
		pn := 1 - conf
		return decision.Answer{Kind: decision.KindExtract, Value: &value, PNull: &pn, Span: &decision.Span{Text: span}}
	})
}

// ExtractNone responde uma extração sem valor.
func (r *Rule) ExtractNone() *DecisionModel {
	return r.set(func(decision.Request, decision.Question) decision.Answer {
		pn := 0.99
		return decision.Answer{Kind: decision.KindExtract, PNull: &pn}
	})
}

// Score responde um Score no nível de índice level, com a probabilidade p.
func (r *Rule) Score(level int, p float64) *DecisionModel {
	return r.set(func(_ decision.Request, q decision.Question) decision.Answer {
		a := decision.Answer{Kind: decision.KindScore, Score: float64(level), Probabilities: map[string]float64{}}
		if level >= 0 && level < len(q.Levels) {
			a.Probabilities[q.Levels[level]] = p
		}
		return a
	})
}

// Refuse responde com recusa (Refused).
func (r *Rule) Refuse() *DecisionModel {
	return r.set(func(_ decision.Request, q decision.Question) decision.Answer {
		return decision.Answer{Kind: q.Kind, Refused: true}
	})
}

// Func responde com uma função arbitrária.
func (r *Rule) Func(fn func(decision.Request, decision.Question) decision.Answer) *DecisionModel {
	return r.set(fn)
}

// Clear remove a regra.
func (r *Rule) Clear() *DecisionModel {
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	delete(r.m.rules, r.key)
	return r.m
}

// Reset remove todas as regras e o registro de chamadas.
func (m *DecisionModel) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rules = map[string]func(decision.Request, decision.Question) decision.Answer{}
	m.calls = nil
}

// FailNext faz as próximas n chamadas devolverem err.
func (m *DecisionModel) FailNext(n int, err error) { m.fail(n, err) }

// BlockUntilCanceled faz as chamadas bloquearem até o contexto acabar (teste de timeout).
func (m *DecisionModel) BlockUntilCanceled(v bool) {
	m.mu.Lock()
	m.blockOn = v
	m.mu.Unlock()
}

// Calls devolve os pedidos recebidos, em ordem.
func (m *DecisionModel) Calls() []decision.Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]decision.Request(nil), m.calls...)
}

// Asked informa se alguma chamada incluiu a pergunta de chave key.
func (m *DecisionModel) Asked(key string) bool {
	for _, c := range m.Calls() {
		if _, ok := c.Questions[key]; ok {
			return true
		}
	}
	return false
}

// Decide implementa decision.DecisionModel.
func (m *DecisionModel) Decide(ctx context.Context, req decision.Request) (decision.Response, error) {
	if err := ctx.Err(); err != nil {
		return decision.Response{}, err
	}
	m.mu.Lock()
	m.calls = append(m.calls, req)
	block := m.blockOn
	m.mu.Unlock()
	if block {
		<-ctx.Done()
		return decision.Response{}, ctx.Err()
	}
	if err := m.take(); err != nil {
		return decision.Response{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	answers := make(map[string]decision.Answer, len(req.Questions))
	for k, q := range req.Questions {
		if fn, ok := m.rules[k]; ok {
			answers[k] = fn(req, q)
		} else {
			answers[k] = decision.Answer{Kind: q.Kind, Refused: true}
		}
	}
	return decision.Response{Answers: answers, RequestID: "fake-" + strconv.Itoa(len(m.calls)), Model: req.Model}, nil
}

// ErrScriptExhausted é devolvido pelo fake de LLM quando o roteiro acabou.
var ErrScriptExhausted = errors.New("gobotlibtest: roteiro do LLM esgotado")

// LLM é o fake roteirizado de llm.Model: devolve os turnos na ordem em que foram
// enfileirados e, depois, ErrScriptExhausted.
type LLM struct {
	mu     sync.Mutex
	script []llmStep
	calls  []llm.ModelRequest
	n      int
}

type llmStep struct {
	turn llm.ModelTurn
	err  error
}

// NewLLM cria o fake sem roteiro.
func NewLLM() *LLM { return &LLM{} }

func (l *LLM) push(s llmStep) *LLM {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.script = append(l.script, s)
	return l
}

// ThenText enfileira um turno de texto livre.
func (l *LLM) ThenText(text string) *LLM { return l.push(llmStep{turn: llm.ModelTurn{Text: text}}) }

// ThenTool enfileira um turno com uma chamada de ferramenta (args em JSON).
func (l *LLM) ThenTool(name, argsJSON string) *LLM {
	l.mu.Lock()
	l.n++
	id := "call-" + strconv.Itoa(l.n)
	l.mu.Unlock()
	return l.push(llmStep{turn: llm.ModelTurn{ToolCalls: []llm.ToolCall{{ID: id, Name: name, Args: []byte(argsJSON)}}}})
}

// ThenTurn enfileira um turno arbitrário.
func (l *LLM) ThenTurn(t llm.ModelTurn) *LLM { return l.push(llmStep{turn: t}) }

// ThenError enfileira uma falha.
func (l *LLM) ThenError(err error) *LLM {
	if err == nil {
		err = ErrInjected
	}
	return l.push(llmStep{err: err})
}

// Reset limpa o roteiro e o registro de chamadas.
func (l *LLM) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.script, l.calls, l.n = nil, nil, 0
}

// Calls devolve os pedidos recebidos, em ordem.
func (l *LLM) Calls() []llm.ModelRequest {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]llm.ModelRequest(nil), l.calls...)
}

// Remaining devolve quantos turnos do roteiro ainda não foram usados.
func (l *LLM) Remaining() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.script)
}

// Next implementa llm.Model.
func (l *LLM) Next(ctx context.Context, req llm.ModelRequest) (llm.ModelTurn, error) {
	if err := ctx.Err(); err != nil {
		return llm.ModelTurn{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, req)
	if len(l.script) == 0 {
		return llm.ModelTurn{}, fmt.Errorf("%w (chamada %d)", ErrScriptExhausted, len(l.calls))
	}
	s := l.script[0]
	l.script = l.script[1:]
	return s.turn, s.err
}
