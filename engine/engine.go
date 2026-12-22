// Package engine define a interface comum dos motores de conversa (seção 10.1)
// e os passos compartilhados entre eles: perguntar o campo, montar a
// confirmação, cancelar, encaminhar a um humano e tratar os botões.
//
// Os motores concretos ficam em engine/programmed, engine/guided, engine/agent
// e engine/hybrid.
package engine

import (
	"context"
	"log/slog"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

// Engine é um motor de conversa. Todos os motores leem e escrevem a mesma
// Session neutra, para que o híbrido troque de motor no meio da conversa.
//
// Garantias do contrato (gobotlibtest.RunEngineContract):
//   - nunca define Submit sem a confirmação do usuário (payload do botão);
//   - nunca grava no rascunho um valor que falhe nos validadores;
//   - sempre produz ao menos uma resposta por mensagem;
//   - respeita mensagens Locked;
//   - não age sobre decisões em BandReject nem sobre respostas Refused.
type Engine interface {
	// Step processa uma mensagem (ou um lote combinado) e altera a sessão.
	// O Bot é quem salva a sessão e entrega o Submit ao SubmissionSink.
	Step(ctx context.Context, env *Env, s *domain.Session, in domain.InboundMessage) (StepResult, error)
}

// StepResult é o resultado de um passo.
type StepResult struct {
	// Messages são as respostas (catálogo ou texto), antes da renderização.
	Messages []message.Message
	// Submit só pode ser true pelo caminho programado de confirmação.
	Submit bool
	Events []domain.Event
}

// Env reúne as dependências de um turno. O Bot a monta a cada turno.
type Env struct {
	Flow      flow.Flow
	Catalog   *message.Catalog
	Decider   *decision.Decider
	LLM       llm.Model
	Knowledge domain.KnowledgeBase
	Tools     []tool.Tool
	Clock     domain.Clock
	Logger    *slog.Logger
	// MaxAttempts é o número de tentativas inválidas antes de oferecer um humano.
	MaxAttempts int
	// LLMFailureLimit é o limite de falhas consecutivas do LLM (A-06).
	LLMFailureLimit int
	// History é o histórico recente, sem a mensagem atual.
	History []domain.Entry
	// TraceID correlaciona o turno (ID da última mensagem).
	TraceID string
}

// Requirements declara o que um motor exige da composição. O Bot.New confere
// tudo isso e falha cedo.
type Requirements struct {
	// FieldBands: todo campo usado pela camada de decisão precisa de
	// form.Describe e form.Bands (campos Programmed() são dispensados).
	FieldBands bool
	// FlowQuestions são as perguntas de fluxo cujas faixas o fluxo deve declarar.
	FlowQuestions []string
	// Decider: o motor precisa de um decision.Decider.
	Decider bool
	// LLM: o motor precisa de um llm.Model.
	LLM bool
	// Agent: o motor sabe conduzir fluxos em modo agente.
	Agent bool
}

// Merge combina duas declarações de requisitos.
func (r Requirements) Merge(o Requirements) Requirements {
	r.FieldBands = r.FieldBands || o.FieldBands
	r.Decider = r.Decider || o.Decider
	r.LLM = r.LLM || o.LLM
	r.Agent = r.Agent || o.Agent
	for _, k := range o.FlowQuestions {
		found := false
		for _, e := range r.FlowQuestions {
			found = found || e == k
		}
		if !found {
			r.FlowQuestions = append(r.FlowQuestions, k)
		}
	}
	return r
}

// RequirementsProvider é implementada por motores que têm requisitos.
// Motores que não a implementam (como o programado) não exigem nada.
type RequirementsProvider interface {
	// Requirements declara o que o motor exige da composição.
	Requirements() Requirements
}

// RequirementsOf devolve os requisitos de um motor.
func RequirementsOf(e Engine) Requirements {
	if p, ok := e.(RequirementsProvider); ok {
		return p.Requirements()
	}
	return Requirements{}
}
