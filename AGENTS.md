# AGENTS.md — gobotlib

Guia para agentes de código (e pessoas) que **usam** ou **alteram** a lib.
Idioma do projeto: **português (pt-BR)** em godoc, comentários, mensagens e testes. Identificadores de código seguem o padrão Go (inglês onde já é assim: `Bot`, `Handle`, `Session`).

`github.com/np-d/gobotlib` conduz conversas de chatbot que **coletam dados por formulário** em várias mensagens. Quatro motores intercambiáveis (programado, guiado, agente, híbrido) e um runtime assíncrono opcional. A raiz só usa a biblioteca padrão.

Fontes de verdade, em ordem: **godoc das portas** (`ports.go`, `runtime/queue.go`, `decision/model.go`) → `docs/IMPLEMENTATION_NOTES.md` (desvios e decisões) → `README.md` → `PLAN.md` / `arquitetura-chatbot-whatsapp.md` (v0.4, histórico; em conflito, as notas e o código prevalecem).

## Comandos

```bash
go build ./... && go vet ./... && gofmt -l . && go test -cover ./...   # raiz (deve sair limpo; gofmt -l não imprime nada)
go test ./pacote -run TestNome                                          # um teste
go run ./examples/cadastro                                              # exemplo interativo no terminal
cd adapters/redis && go test ./...                                      # CADA adaptador é outro módulo
```

- **Multi-módulo.** `./...` na raiz **não** compila nem testa `adapters/*` (cada um tem `go.mod` próprio com `replace github.com/np-d/gobotlib => ../..`). Se mexer em tipo/porta público, rode os 4 adaptadores: `redis`, `whatsapp`, `openrouter`, `otel`.
- `go test -race` exige cgo/gcc; no Windows sem compilador C não roda. Rode em CI/ambiente com gcc quando mexer em concorrência (`Locker`, `SessionStore`, `Processor`).
- `adapters/redis`: os testes unitários usam miniredis; `integration_test.go` (build tag `integration`) exige um Redis ≥ 7.2 real com AOF e `GOBOT_REDIS_ADDR` definida (`go test -tags integration -run Integration ./...`). `go.work` está no `.gitignore`.
- `go.mod` da raiz: Go 1.27.1 e **nenhum `require`**. Não adicione dependência à raiz; dependência externa só dentro de `adapters/*`.

## Mapa do repositório

| Caminho | Papel |
|---|---|
| `bot.go`, `options.go`, `hooks.go`, `ports.go`, `types.go`, `errors.go` | Raiz `gobotlib`: `Bot`, `New`, options, portas, aliases de domínio, erros sentinela |
| `internal/domain` | Tipos de domínio reais (`Session`, `InboundMessage`, `Result`, ...). A raiz os reexporta por **alias** (evita ciclo de import) |
| `form`, `form/validate` | Form tipado `form.New[T]` com acessores (sem reflection); validadores `Email`, `CPF`, `CNPJ`, `CEP`, `ViaCEP`, `MinLen`, `MaxLen`, `Regexp`, `Range` |
| `flow` | `flow.New(nome, WithForm, WithGoal, WithTrigger, WithDecisionBands, WithGreeting)` |
| `decision` | `Decider`, `DecisionModel` (porta), `Bands{Act,Reject}`, perguntas (`QRoute`, `QHasValue`, `QFieldToFix`, `QFrustration`, `QExactValue`, `QPreservesFacts`), auditoria |
| `message` | `Catalog` (chave → texto), modos `Fixed`/`Tailored`/`Locked`, `Tailor`, textos padrão pt-BR |
| `llm`, `tool` | Porta `llm.Model` (`Next`) e ferramentas do agente (`tool.Tool`, JSON Schema, idempotência) |
| `engine`, `engine/{programmed,guided,agent,hybrid}` | Interface `Engine`, `Env`, `Requirements`, passos compartilhados e os 4 motores |
| `runtime` | `Ingress` → `Queue` → `Processor` (debounce + `Locker`) → `Queue` → `Deliverer` |
| `telemetry` | Porta `Tracer` (folha, sem dependências); no-op por padrão |
| `gobotlibtest` | Fakes de todas as portas, `Kit`, `Harness`, `FakeClock`, modelos roteirizados, suítes `Run*Contract` |
| `adapters/redis` | `SessionStore`, `Queue`, `Locker`, `Buffer` (Redis ≥ 7.2, AOF, `noeviction`; sem Cluster) |
| `adapters/whatsapp` | `Sender` + `Webhook` (`http.Handler`) para a Cloud API da Meta |
| `adapters/openrouter` | Um `Client` que implementa `llm.Model` **e** `decision.DecisionModel` |
| `adapters/otel` | `Tracer` OpenTelemetry (`telemetry.Tracer`) |
| `examples/cadastro` | Programa completo de referência (copie dele) |

Camadas de import (cada uma só importa as de cima): `internal/domain`, `llm` → `decision`, `form` → `message`, `tool` → `flow` → `engine` e `engine/*` → raiz → `runtime` → `gobotlibtest`. **Motores não importam a raiz.** Se precisar de um tipo na raiz e nos motores, ele vive em `internal/domain` e ganha alias em `types.go`.

## Invariantes (nunca quebre; `gobotlibtest.RunEngineContract` as verifica)

1. **O modelo nunca grava o valor final.** Todo valor passa por *parse → validadores → ancoragem (`form.Anchor`, o valor tem de aparecer no texto do usuário) → verificador → acessor*. Modelos só **decidem** (escolha, sim/não, extração).
2. **"Confirmar" não é uma opção do modelo.** O envio só ocorre pelo botão `engine.PayloadConfirm` com a sessão em `StateConfirming`.
3. **Falha fechada.** Resposta de outro tipo, probabilidade inválida, opção fora da allowlist ou recusa viram `Refused`; ausência de resposta nunca é "sim". Nada automático em `BandReject`.
4. **Uma conversa por vez.** Duas mensagens da mesma conversa nunca rodam juntas (`Locker` por conversa no runtime; fora dele, serialize você).
5. **Todo turno produz ao menos uma resposta.**
6. **Ordem da confirmação:** `SubmissionSink` (idempotente por `Submission.SessionID`) → salvar sessão → responder. Falha do sink devolve erro **sem** salvar a sessão; o reprocesso reenvia com o mesmo `SessionID`.
7. **Idempotência por `Session.LastMessageID`:** reprocessar a mesma mensagem devolve as mesmas respostas (`EventReplayed`). Respostas têm ID `{idMsg}:{índice}` (`gobotlib.OutboundID`).
8. **`HistoryStore` e `ConversationLog` nunca bloqueiam a resposta:** falha vira evento (`history_failed`/`log_failed`) + log.
9. **Resumo de confirmação é `Locked`:** nunca é reescrito por LLM. Valores sensíveis (CPF etc.) usam `form.Programmed()` e nunca vão a modelos.
10. **Privacidade:** nunca coloque texto do usuário, valores de campos, telefone, token ou chave de conversa em logs, erros, métricas, spans (nível `Always`) ou auditoria.
11. **Sem estado global mutável, sem `init` com efeito, sem ler ambiente, sem `os.Exit`.** Tabelas exportadas são funções que devolvem cópias (`agent.ReservedToolNames()`, `decision.FlowQuestionKeys()`). Goroutines só existem dentro de `Run(ctx)` (ou escopadas à chamada e juntadas antes de retornar, como `Decider.AskParallel`).

## Como usar a lib

### 1. Defina o form, o fluxo e o catálogo

```go
type Cadastro struct{ Nome, Email, CPF string }

bands := decision.Bands{Act: 0.9, Reject: 0.6}
def := form.New[Cadastro]("cadastro",
    form.String("nome", func(c *Cadastro) *string { return &c.Nome },
        form.Ask("ask.nome"), form.Describe("nome completo"), form.Label("Nome"),
        form.Bands(bands), form.Validate(validate.MinLen(3))),
    form.String("cpf", func(c *Cadastro) *string { return &c.CPF },
        form.Ask("ask.cpf"), form.Label("CPF"), form.Programmed(), form.Validate(validate.CPF)),
    form.Confirm("confirm.summary"),
)
fl, err := flow.New("cadastro", flow.WithForm(def),
    flow.WithDecisionBands(map[string]decision.Bands{ // só guiado/híbrido
        decision.QRoute: {Act: .9, Reject: .6}, decision.QHasValue: {Act: .8, Reject: .5},
        decision.QFieldToFix: {Act: .8, Reject: .5}, decision.QFrustration: {Act: .9, Reject: .5},
        decision.QExactValue: {Act: .9, Reject: .6}}))

cat := message.NewCatalog(); cat.Set("ask.nome", "Qual é o seu nome completo?") // toda chave Ask/Greeting/Confirm precisa existir
```

- Construtores de campo: `String`, `Int`, `Float`, `Bool`, `Date`, `Time`, `Duration`, `OneOf`. Opções: `Ask`, `Describe`, `Label`, `Bands`, `Verify`, `ExtractAs`, `Choices`, `Interpreted`, `Programmed`, `Optional`, `Validate`. Validação cruzada: `form.Check`.
- `Describe` + `Bands` são **obrigatórios** em todo campo usado pela camada de decisão (todos, exceto `Programmed()`) quando o motor é guiado/híbrido (ou agente com `Decider`).
- Erros de validação devolvem chave de catálogo (`form.NewValidationError(key, msg)`); as chaves `error.*` já existem em `message/defaults.go`.
- Chaves padrão da lib (`confirm.*`, `button.*`, `cancelled`, `handoff.*`, `info.*`, `error.*`, `edit.which`) têm texto pt-BR; sobrescreva com `Catalog.Set` ou `message.WithEntries`.

### 2. Monte o Bot (`gobotlib.New` valida tudo e falha cedo)

```go
bot, err := gobotlib.New(sessionStore,           // porta obrigatória
    gobotlib.WithFlows(fl),
    gobotlib.WithSubmissionSink(sink),           // obrigatório se algum fluxo tem form
    gobotlib.WithCatalog(cat),
    gobotlib.WithEngine(guided.New()),           // padrão: programmed.New()
    gobotlib.WithDecider(decider),               // guiado/híbrido
    gobotlib.WithLLM(llmModel),                  // agente, RAG, mensagens Tailored
    gobotlib.WithHistory(h), gobotlib.WithConversationLog(l),
    gobotlib.WithTracer(tr), gobotlib.WithLogger(slog), gobotlib.WithHooks(hook),
)
res, err := bot.Handle(ctx, inbound)             // ou HandleBatch(ctx, lote): um turno só, mesma conversa
// entregue res.Messages por um Sender; res.Submission != nil quando o form foi confirmado; res.Events para métricas
```

Padrões: sessão TTL 1 h (`WithSessionTTL`), 3 tentativas inválidas até oferecer humano (`WithMaxAttempts`), 3 falhas de LLM travam a conversa no programado (`WithLLMFailureLimit`), histórico de 10 mensagens (`WithHistorySize`). `Bot.HasActiveSession` informa se há sessão em `collecting`/`confirming` (o runtime usa para o debounce). Erros: `ErrInvalidConfig`, `ErrNoFlow`, `ErrVersionConflict` (transitório), `ErrLockLost` (transitório) etc. — sempre `errors.Is`.

### 3. Escolha o motor

| Motor | Construção | Exige | Quando |
|---|---|---|---|
| Programado | `programmed.New()` | nada | Sem modelos; determinístico. Também é o fallback |
| Guiado | `guided.New(guided.WithFallback, WithAgent, WithHandler)` | `Decider`, faixas por campo e por fluxo | Linguagem livre com o **código** executando a ação escolhida (Router e Extractor em duas chamadas paralelas) |
| Agente | `agent.New(agent.WithDeferredReply(...), WithMaxSteps, WithTranscriptLimit, WithTools, WithSystemPrompt)` | `llm.Model` | LLM conduz com tool calling; ferramentas em série. **Sempre configure `WithDeferredReply`** (`ReplyIfMissing`/`ReplyAlways`) |
| Híbrido | `hybrid.New(programmed.New(), guided.New(), hybrid.WithPolicy(...))` | o que o interpretador exigir | Escolhe por turno: `PerField`, `PerFlow`, `Escalate(n)`, `FallbackAfter(n)`, `ByDecision`. Primeira política que decide vence; `FallbackAfter` vem **antes** das que forçam `Interpreted` |

Fluxo sem form só roda com motor com agente. Ferramentas de negócio: implemente `tool.Tool` (`Spec` com JSON Schema + `Execute`); use `Call.IdempotencyKey` em efeitos externos; `Preconditioner` para pré-condições; nomes reservados são rejeitados.

### 4. Canais sem botões

O envio do form depende de `PayloadConfirm`. Em canal sem botões o `Deliverer` vira menu numerado, mas **nada** converte "1" de volta em payload: o adaptador deve mapear. No WhatsApp, mantenha menus ≤ 3 botões / 10 itens de lista, senão cai para texto numerado e o form trava.

### 5. Runtime assíncrono (opcional)

```go
ing, _  := runtime.NewIngress(inQueue)                                   // webhook: ing.Submit(ctx, msg)
proc, _ := runtime.NewProcessor(bot, inQueue, outQueue, locker, buffer)  // debounce 5 s (sem sessão ativa) / 2 s; nunca soma janelas
del, _  := runtime.NewDeliverer(outQueue, map[gobotlib.ChannelID]gobotlib.Sender{"whatsapp": snd}, runtime.WithDeadLetter(dlq))
go proc.Run(ctx); go del.Run(ctx)   // cancelar o ctx encerra; o lote em andamento termina
```

`Queue.PublishUnique` só retorna depois de gravar de forma durável; dedup por `canal:id`. Só erros `Retryable` (`gobotlib.MarkRetryable`) são reenviados pelo `Deliverer`.

### 6. Adaptadores prontos

```go
// WhatsApp: Sender + Webhook (http.Handler; a app sobe o servidor)
snd, _  := whatsapp.NewSender(whatsapp.WithAccessToken(t), whatsapp.WithPhoneNumberID(id))
hook, _ := whatsapp.NewWebhook(ingress, whatsapp.WithVerifyToken(v), whatsapp.WithAppSecret(s)) // ingress é um gobotlib.Inbox
mux.Handle("/webhook/whatsapp", hook)
// Redis: a app abre a conexão (UniversalClient); o adaptador nunca lê ambiente
store, _ := redisstore.NewSessionStore(rdb, redisstore.WithPrefix("bot"))
queue, _ := redisstore.NewQueue(rdb, "inbound"); locker, _ := redisstore.NewLocker(rdb); buf, _ := redisstore.NewBuffer(rdb)
// OpenRouter: um Client serve decision.DecisionModel e llm.Model
c, _ := openrouter.New(openrouter.WithAPIKey(k), openrouter.WithChatModel("..."), openrouter.WithDecisionModel("..."))
dec, _ := decision.NewDecider(c, decision.WithTimeout(5*time.Second), decision.WithFallbackModel(outro))
// OTel: tr, _ := otel.New(otel.WithTracerProvider(tp)); depois WithTracer na raiz e WithIngressTracer/WithTracer/WithDelivererTracer no runtime
```

Os imports dos pacotes têm nome diferente do diretório: `adapters/redis` → `redisstore`, `adapters/otel` → `otel` (da lib, não do OTel oficial; use alias).

## Testar (sem rede, sem relógio real, sem aleatoriedade)

```go
h, kit, _ := gobotlibtest.NewCadastroHarness(t, guided.New())
kit.Decisions.On("rota").Choose("responder_campo", 0.97)
kit.Decisions.On("extrai_nome").Extract("Maria", 0.97)
kit.Decisions.On("confirma_nome").Yes(0.97)
h.User("Maria").ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
h.Confirm().ExpectSubmissions(1)
```

- `gobotlibtest.NewKit()` entrega fakes ligados (`kit.Options()` + `kit.Sessions` como 1º argumento de `gobotlib.New`). Injete falhas com `FailNext`; avance o tempo com `kit.Clock.Advance`.
- **Novo adaptador/porta?** Rode a suíte de contrato: `RunSessionStoreContract`, `RunHistoryStoreContract`, `RunConversationLogContract`, `RunSubmissionSinkContract`, `RunSenderContract`, `RunQueueContract`, `RunLockerContract`, `RunBufferContract`, `RunDecisionModelContract`. TTL feito pelo servidor → `ContractOptions{SkipTTL: true}`.
- **Novo motor?** Passe por `gobotlibtest.RunEngineContract(t, func() engine.Engine {...})`.
- Nenhum teste da lib dorme. Exceções documentadas: `time.After(5s)` como watchdog nas suítes de fila e timeout real de 5 ms nos testes do `Decider`.

## Convenções ao alterar código

- Todo símbolo exportado tem godoc em pt-BR; o godoc da **porta** é o contrato — atualize-o junto com o comportamento.
- Erros: sentinelas de `internal/domain` envolvidas com `%w`; mensagens sem dados do usuário.
- Mudança de comportamento em porta ⇒ atualize a suíte `Run*Contract` e rode-a contra os fakes **e** contra o adaptador real.
- Cada atributo de telemetria declara seu nível (`Always`, `DebugOnly`, `Sensitive`); valores do usuário só `Sensitive`.
- Novas options seguem o padrão funcional (`WithX`) e validam em `New`, não em runtime.
- Novo comportamento do `Bot` ⇒ teste em `bot_test.go`/`trace_test.go`; novo passo de motor ⇒ teste no pacote do motor **e** cenário no contrato.
- Desvio de arquitetura ⇒ registre em `docs/IMPLEMENTATION_NOTES.md`.

## Armadilhas conhecidas

- `docs/IMPLEMENTATION_NOTES.md` e o `README.md` ainda dizem que `adapters/*` não existem; **existem** (4 módulos). Confie no código.
- `README` diz "só biblioteca padrão" para a raiz: vale só para a raiz; adaptadores têm dependências próprias (`go-redis`, SDK do OpenRouter em beta — fixe a versão, `OpenTelemetry`).
- Campo sem `Describe`/`Bands`, fluxo sem `WithDecisionBands`, chave ausente no catálogo ou ferramenta com nome reservado fazem `gobotlib.New` falhar: corrija a configuração, não relaxe a validação.
- `Session` terminal (`completed`/`cancelled`) permanece até o TTL de propósito (idempotência do clique de confirmação); `HasActiveSession` só vale para `collecting`/`confirming`.
- `parseYesNo` do motor programado **não** aceita "confirmo" (cancelaria o atendimento por engano).
- `Session.DecisionFailures` (política `FallbackAfter`) e o contador de falhas de LLM (trava no programado) são independentes.
- Redis Cluster não é suportado (scripts tocam chaves de conversas diferentes).
- Sem `WithTracer` vale o no-op; `Bot` com `WithTracer` sobrescreve o tracer vindo do contexto do runtime.
