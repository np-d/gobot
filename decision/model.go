// Package decision implementa a camada de decisão (seção 12): a porta
// DecisionModel, o Decider, os papéis, as perguntas e as faixas de confiança.
//
// Modelos de decisão respondem perguntas tipadas com probabilidades; o código
// age sobre as respostas. Nenhum modelo de decisão grava dados definitivos.
package decision

import (
	"context"
	"time"
)

// DecisionModel é a porta dos modelos de decisão. Uma chamada responde várias
// perguntas sobre o mesmo estado.
//
// Contrato (RunDecisionModelContract):
//   - devolve uma Answer para cada chave pedida (recusas e ausências viram Refused);
//   - nunca devolve tipo diferente do pedido sem marcar Refused;
//   - Probabilities são indexadas por ID de opção, qualquer que seja a ordem recebida;
//   - erros transitórios implementam Retryable; erros de capability não;
//   - o adaptador não aplica limiares nem decide nada: só traduz.
type DecisionModel interface {
	// Decide responde as perguntas do pedido.
	Decide(ctx context.Context, req Request) (Response, error)
}

// Request é um pedido de decisão.
type Request struct {
	// Model é o modelo resolvido pelo Decider a partir do papel.
	Model string
	// State é o estado sobre o qual as perguntas são feitas.
	State State
	// Questions indexa as perguntas pelo ID.
	Questions map[string]Question
	// RefDate é a referência para datas relativas ("amanhã").
	RefDate time.Time
	// TraceID correlaciona o pedido (wamid).
	TraceID string
}

// HistoryLine é uma linha do histórico enviada como contexto.
type HistoryLine struct {
	Role string // "user" ou "bot"
	Text string
}

// FormState é o estado estruturado do form enviado aos modelos.
type FormState struct {
	Name    string
	Filled  map[string]string
	Missing []string
	Current string
}

// State é o estado enviado ao modelo: o estado do form, as últimas N mensagens
// e a mensagem atual. Nunca o histórico inteiro. O Decider nunca o audita.
type State struct {
	Form    *FormState
	History []HistoryLine
	Message string
}

// Kind é o tipo de uma pergunta de decisão.
type Kind int

// Tipos de pergunta.
const (
	// KindNoul: probabilidade do "sim".
	KindNoul Kind = iota
	// KindChoice: uma opção de um conjunto.
	KindChoice
	// KindScore: posição numa escala ordenada.
	KindScore
	// KindExtract: valor tipado extraído do estado.
	KindExtract
)

// String devolve o nome do tipo.
func (k Kind) String() string {
	switch k {
	case KindNoul:
		return "noul"
	case KindChoice:
		return "choice"
	case KindScore:
		return "score"
	case KindExtract:
		return "extract"
	}
	return "unknown"
}

// Option é uma opção de uma pergunta Choice.
type Option struct {
	ID          string
	Description string
}

// ExtractKind é o tipo do valor de uma extração.
type ExtractKind int

// Tipos de extração.
const (
	ExtractText ExtractKind = iota
	ExtractNumber
	ExtractDate
	ExtractTime
	ExtractDateTime
	ExtractDuration
)

// ExtractSpec descreve uma extração.
type ExtractSpec struct {
	Kind          ExtractKind
	Multi         bool
	NullThreshold float64
}

// Question é uma pergunta de decisão. Todo o significado vai em Instructions:
// o ID não é enviado ao modelo.
type Question struct {
	Kind         Kind
	Instructions string
	Options      []Option     // Choice
	Levels       []string     // Score, do menor para o maior
	Extract      *ExtractSpec // Extract
}

// Span é o trecho do estado de onde um valor extraído saiu.
type Span struct {
	Start, End int
	Text       string
}

// Answer é a resposta a uma pergunta.
type Answer struct {
	Kind Kind
	// Refused indica recusa, chave ausente ou tipo inesperado (falha fechada).
	Refused       bool
	P             float64            // Noul
	Choice        string             // Choice
	Score         float64            // Score (média ponderada)
	Probabilities map[string]float64 // Choice/Score; sempre indexar por nome
	Confidence    *float64           // ausente em Noul e em alguns provedores
	Value         *string            // Extract; nil = sem valor
	PNull         *float64           // Extract; probabilidade de não haver valor
	Span          *Span              // Extract; trecho de onde o valor saiu
}

// Response é a resposta a um pedido.
type Response struct {
	Answers   map[string]Answer
	RequestID string
	Model     string
	Cost      float64
}

// Role é o papel de uma pergunta; define qual modelo responde.
type Role string

// Papéis de decisão.
const (
	// RoleRouter responde rota, campo_a_corrigir, tem_valor_campo_atual e frustracao.
	RoleRouter Role = "router"
	// RoleExtractor responde as extrações extrai_{campo}.
	RoleExtractor Role = "extractor"
	// RoleVerifier responde confirma_{campo} e texto_preserva_fatos.
	RoleVerifier Role = "verifier"
)
