package decision

import (
	"context"
	"errors"
	"fmt"
	"github.com/np-d/gobotlib/telemetry"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/np-d/gobotlib/internal/domain"
)

// Decider é o serviço sobre a porta DecisionModel: resolve papel → modelo,
// aplica timeout, usa o modelo de reserva e registra a auditoria. Os motores
// nunca chamam a porta diretamente. O Decider não tem faixas padrão: elas vêm
// sempre do campo ou do fluxo.
type Decider struct {
	model    DecisionModel
	roles    map[Role]string
	timeout  time.Duration
	fallback DecisionModel
	audit    AuditSink
	clock    domain.Clock
}

// DeciderOption configura o Decider.
type DeciderOption func(*Decider)

// WithRoleModel define o modelo (versão fixada) de um papel.
func WithRoleModel(role Role, model string) DeciderOption {
	return func(d *Decider) { d.roles[role] = model }
}

// WithTimeout define o tempo máximo de cada chamada ao modelo.
func WithTimeout(t time.Duration) DeciderOption { return func(d *Decider) { d.timeout = t } }

// WithFallbackModel define o modelo de reserva (outro adaptador da mesma
// porta), usado quando o principal falha ou estoura o tempo.
func WithFallbackModel(m DecisionModel) DeciderOption { return func(d *Decider) { d.fallback = m } }

// WithAudit liga a auditoria.
func WithAudit(a AuditSink) DeciderOption { return func(d *Decider) { d.audit = a } }

// WithClock injeta o relógio (usado em RefDate e na medição de duração).
func WithClock(c domain.Clock) DeciderOption { return func(d *Decider) { d.clock = c } }

// NewDecider cria o Decider. O modelo principal é obrigatório.
func NewDecider(model DecisionModel, opts ...DeciderOption) (*Decider, error) {
	if model == nil {
		return nil, fmt.Errorf("%w: Decider sem DecisionModel", domain.ErrInvalidConfig)
	}
	d := &Decider{model: model, roles: map[Role]string{}, clock: domain.SystemClock{}}
	for _, o := range opts {
		o(d)
	}
	if d.timeout < 0 {
		return nil, fmt.Errorf("%w: timeout negativo", domain.ErrInvalidConfig)
	}
	return d, nil
}

// AskOption configura uma chamada.
type AskOption func(*askConfig)

type askConfig struct {
	trace   string
	refDate time.Time
}

// WithTrace define o ID de correlação (wamid) da chamada.
func WithTrace(id string) AskOption { return func(c *askConfig) { c.trace = id } }

// WithRefDate define a data de referência para datas relativas.
func WithRefDate(t time.Time) AskOption { return func(c *askConfig) { c.refDate = t } }

// Ask faz uma chamada para o papel. Devolve uma resposta para cada pergunta:
// recusas, chaves ausentes e tipos inesperados viram Refused (falha fechada).
// Se o modelo principal e o de reserva falharem, devolve ErrDecisionUnavailable.
func (d *Decider) Ask(ctx context.Context, role Role, state State, qs map[string]Question, opts ...AskOption) (map[string]Answer, error) {
	if len(qs) == 0 {
		return map[string]Answer{}, nil
	}
	cfg := askConfig{refDate: d.clock.Now()}
	for _, o := range opts {
		o(&cfg)
	}
	req := Request{Model: d.roles[role], State: state, Questions: qs, RefDate: cfg.refDate, TraceID: cfg.trace}
	keys := questionKeys(qs)
	ctx, span := telemetry.Start(ctx, "decision.ask", telemetry.String("decision.role", string(role)), telemetry.Int("decision.questions", len(qs)),
		telemetry.Debug(telemetry.String("decision.model", req.Model)), telemetry.Debug(telemetry.String("decision.keys", strings.Join(keys, ","))))
	defer span.End()

	start := d.clock.Now()
	resp, err := d.call(ctx, d.model, req)
	usedFallback := false
	if err != nil && d.fallback != nil && ctx.Err() == nil {
		d.record(ctx, AuditRecord{Type: "call", TraceID: cfg.trace, Model: req.Model, Role: role, Questions: keys, Err: err.Error(), Duration: d.clock.Now().Sub(start)})
		resp, err = d.call(ctx, d.fallback, req)
		usedFallback = true
		span.AddEvent("decision.fallback_model")
	}
	if err != nil {
		span.RecordError(err)
		d.record(ctx, AuditRecord{Type: "call", TraceID: cfg.trace, Model: req.Model, Role: role, Questions: keys, UsedFallback: usedFallback, Err: err.Error(), Duration: d.clock.Now().Sub(start)})
		return nil, fmt.Errorf("%w: %w", domain.ErrDecisionUnavailable, err)
	}
	answers := sanitize(qs, resp.Answers)
	d.record(ctx, AuditRecord{Type: "call", TraceID: cfg.trace, RequestID: resp.RequestID, Model: firstNonEmpty(resp.Model, req.Model), Role: role,
		Questions: keys, Answers: summarize(answers), UsedFallback: usedFallback, Duration: d.clock.Now().Sub(start)})
	return answers, nil
}

// call chama o modelo com o timeout. O adaptador deve respeitar o contexto
// (contrato da porta).
func (d *Decider) call(ctx context.Context, m DecisionModel, req Request) (Response, error) {
	if d.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d.timeout)
		defer cancel()
	}
	return m.Decide(ctx, req)
}

// ParallelResult reúne as respostas das duas chamadas paralelas.
type ParallelResult struct {
	Router       map[string]Answer
	Extractor    map[string]Answer
	RouterErr    error
	ExtractorErr error
}

// AskParallel faz as chamadas do papel Router e do papel Extractor em duas
// chamadas separadas e em paralelo (A-13). As goroutines vivem só durante a
// chamada e são encerradas com o contexto antes de a função retornar.
func (d *Decider) AskParallel(ctx context.Context, state State, router, extractor map[string]Question, opts ...AskOption) ParallelResult {
	var res ParallelResult
	var wg sync.WaitGroup
	if len(router) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res.Router, res.RouterErr = d.Ask(ctx, RoleRouter, state, router, opts...)
		}()
	}
	if len(extractor) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res.Extractor, res.ExtractorErr = d.Ask(ctx, RoleExtractor, state, extractor, opts...)
		}()
	}
	wg.Wait()
	return res
}

// Outcome registra na auditoria a faixa aplicada e a ação tomada para uma pergunta.
func (d *Decider) Outcome(ctx context.Context, traceID string, role Role, key string, band Band, action string) {
	d.record(ctx, AuditRecord{Type: "outcome", TraceID: traceID, Role: role, Key: key, Band: band, Action: action})
}

func (d *Decider) record(ctx context.Context, r AuditRecord) {
	if d.audit != nil {
		d.audit.Record(ctx, r)
	}
}

func questionKeys(qs map[string]Question) []string {
	keys := make([]string, 0, len(qs))
	for k := range qs {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// sanitize aplica a falha fechada: uma resposta para cada pergunta, com
// Refused quando falta, tem tipo diferente do pedido ou é inconsistente.
func sanitize(qs map[string]Question, got map[string]Answer) map[string]Answer {
	out := make(map[string]Answer, len(qs))
	for k, q := range qs {
		a, ok := got[k]
		if !ok || a.Refused || a.Kind != q.Kind || !consistent(q, a) {
			out[k] = Answer{Kind: q.Kind, Refused: true}
			continue
		}
		out[k] = a
	}
	return out
}

func consistent(q Question, a Answer) bool {
	switch q.Kind {
	case KindNoul:
		return !math.IsNaN(a.P) && a.P >= 0 && a.P <= 1
	case KindChoice:
		return slices.ContainsFunc(q.Options, func(o Option) bool { return o.ID == a.Choice })
	case KindScore:
		return !math.IsNaN(a.Score) && a.Score >= 0 && len(q.Levels) > 0
	case KindExtract:
		return true
	}
	return false
}

// IsUnavailable informa se err indica que a camada de decisão falhou.
func IsUnavailable(err error) bool { return errors.Is(err, domain.ErrDecisionUnavailable) }
