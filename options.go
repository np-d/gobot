package gobotlib

import (
	"context"
	"github.com/np-d/gobotlib/telemetry"
	"log/slog"
	"time"

	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

// Hook recebe os eventos da lib (mensagem recebida, decisão tomada, form
// submetido, fallback, falhas de gravação...). Métricas e tracing são ligados
// pela aplicação a partir dos hooks; a lib não importa OpenTelemetry. Hooks
// rodam de forma síncrona e não devem bloquear.
type Hook func(ctx context.Context, e Event)

type config struct {
	flows       []flow.Flow
	engine      engine.Engine
	decider     *decision.Decider
	llm         llm.Model
	history     HistoryStore
	historySize int
	convLog     ConversationLog
	sink        SubmissionSink
	knowledge   KnowledgeBase
	catalog     *message.Catalog
	tools       []tool.Tool
	failLimit   int
	ttl         time.Duration
	maxAttempts int
	clock       Clock
	logger      *slog.Logger
	tracer      telemetry.Tracer
	hooks       []Hook
}

// Option configura o Bot.
type Option func(*config)

// WithFlows registra os fluxos definidos pela aplicação.
func WithFlows(f ...flow.Flow) Option { return func(c *config) { c.flows = append(c.flows, f...) } }

// WithEngine define o motor (programado, guiado, agente ou híbrido). O padrão é o programado.
func WithEngine(e engine.Engine) Option { return func(c *config) { c.engine = e } }

// WithDecider define a camada de decisão; obrigatório para os motores guiado e híbrido.
func WithDecider(d *decision.Decider) Option { return func(c *config) { c.decider = d } }

// WithLLM define o LLM do modo agente, do RAG e das mensagens Tailored.
func WithLLM(m llm.Model) Option { return func(c *config) { c.llm = m } }

// WithHistory define o HistoryStore (contexto recente enviado aos modelos).
// Falha no HistoryStore é registrada e reportada por hook, mas não impede a
// resposta ao usuário.
func WithHistory(h HistoryStore) Option { return func(c *config) { c.history = h } }

// WithHistorySize define quantas mensagens recentes vão de contexto aos modelos (padrão 10).
func WithHistorySize(n int) Option { return func(c *config) { c.historySize = n } }

// WithConversationLog liga o registro permanente da conversa. Opcional. Falha
// no ConversationLog é registrada e reportada por hook, mas não impede a
// resposta ao usuário.
func WithConversationLog(l ConversationLog) Option { return func(c *config) { c.convLog = l } }

// WithSubmissionSink define o destino dos forms confirmados; obrigatório se
// algum fluxo tiver form.
func WithSubmissionSink(s SubmissionSink) Option { return func(c *config) { c.sink = s } }

// WithKnowledge define a base de conhecimento (RAG) da ação "duvida".
func WithKnowledge(k KnowledgeBase) Option { return func(c *config) { c.knowledge = k } }

// WithCatalog define o catálogo de mensagens (padrão: só os textos da lib).
func WithCatalog(cat *message.Catalog) Option { return func(c *config) { c.catalog = cat } }

// WithTools registra ferramentas de negócio para o modo agente.
func WithTools(t ...tool.Tool) Option { return func(c *config) { c.tools = append(c.tools, t...) } }

// WithLLMFailureLimit define quantas falhas consecutivas do LLM travam a
// conversa no motor programado (padrão 3).
func WithLLMFailureLimit(n int) Option { return func(c *config) { c.failLimit = n } }

// WithSessionTTL define o TTL da sessão (padrão 1 hora), renovado a cada mensagem.
func WithSessionTTL(d time.Duration) Option { return func(c *config) { c.ttl = d } }

// WithMaxAttempts define as tentativas inválidas antes de oferecer atendimento humano (padrão 3).
func WithMaxAttempts(n int) Option { return func(c *config) { c.maxAttempts = n } }

// WithClock injeta o relógio.
func WithClock(cl Clock) Option { return func(c *config) { c.clock = cl } }

// WithTracer liga os traces. O tracer vai no contexto de cada turno e toda
// camada abre spans a partir dele. Sem esta option vale o no-op. O adaptador
// pronto para OpenTelemetry está em adapters/otel.
func WithTracer(t telemetry.Tracer) Option { return func(c *config) { c.tracer = t } }

// WithLogger injeta o logger; o padrão descarta os logs.
func WithLogger(l *slog.Logger) Option { return func(c *config) { c.logger = l } }

// WithHooks registra hooks de eventos.
func WithHooks(h ...Hook) Option { return func(c *config) { c.hooks = append(c.hooks, h...) } }
