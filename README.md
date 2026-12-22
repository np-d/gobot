# gobotlib

Biblioteca Go (`github.com/np-d/gobotlib`) para conduzir conversas de chatbot que
coletam dados por formulário, com quatro motores de conversa intercambiáveis
(programado, guiado, agente e híbrido) e um runtime assíncrono opcional.
Só biblioteca padrão; sem `init` com efeito colateral, estado global mutável,
leitura de ambiente ou `os.Exit`.

## Conceitos

| Conceito | Pacote | Em uma frase |
|---|---|---|
| `Bot` | `gobotlib` | Recebe uma mensagem (ou lote) e devolve as respostas. Idempotente por `LastMessageID`. |
| Form tipado | `form` | `form.New[T]`, com acessores tipados (sem reflection), validadores e faixas por campo. |
| Fluxo | `flow` | Form + gatilhos + goal + faixas das perguntas de fluxo. |
| Motor | `engine/...` | `programmed` (sem modelos), `guided` (decisões), `agent` (LLM com ferramentas), `hybrid` (escolhe por turno). |
| Decisão | `decision` | Modelos só **decidem** (escolha, sim/não, extração) e nunca escrevem o dado final; faixas `Act` / `Confirm` / `Reject`. |
| Mensagens | `message` | Catálogo de textos (`Fixed`, `Tailored`, `Locked`); o resumo de confirmação é `Locked` e nunca é reescrito. |
| Runtime | `runtime` | `Ingress` → fila → `Processor` (debounce + lock por conversa) → fila → `Deliverer`. |
| Testes | `gobotlibtest` | Fakes de todas as portas, harness de conversa e suítes `Run{Porta}Contract`. |

Invariantes que a lib garante (e que `gobotlibtest.RunEngineContract` verifica em todo motor):

- o modelo nunca grava o valor final: todo valor passa por *parse → validadores → ancoragem → verificador → acessor*;
- "confirmar" nunca é uma opção do modelo: o envio só acontece pelo botão de confirmação, com a sessão em `confirming`;
- nenhuma ação automática em `BandReject` ou recusa do modelo (falha fechada);
- duas mensagens da mesma conversa nunca rodam ao mesmo tempo (um `Locker` por conversa);
- todo turno produz ao menos uma resposta;
- a ordem da confirmação segue a seção 9.3: `SubmissionSink` (idempotente por `SessionID`) → sessão → respostas.

## Composição mínima

```go
fl, _ := flow.New("cadastro",
    flow.WithForm(definicao),                // form.New[Cadastro](...)
    flow.WithDecisionBands(faixasDoFluxo),   // só para motores guiado/híbrido
)

bot, err := gobotlib.New(sessionStore,
    gobotlib.WithFlows(fl),
    gobotlib.WithSubmissionSink(sink),
    gobotlib.WithCatalog(catalogo),
    // gobotlib.WithEngine(guided.New()), gobotlib.WithDecider(decider), ...
)

res, err := bot.Handle(ctx, inbound)  // ou HandleBatch(ctx, lote): um único turno
// entregue res.Messages pelo Sender do canal
```

`gobotlib.New` valida a composição e devolve erro (`ErrInvalidConfig`, `ErrNoFlow`)
em vez de falhar em produção: campo sem faixas num fluxo guiado, pergunta sem
texto no catálogo, motor que exige `Decider` ou LLM ausente, ferramenta com nome
reservado etc.

Um programa completo, com o mesmo fluxo nos motores programado e híbrido, está
em `examples/cadastro` (`go run ./examples/cadastro`).

## Motor agente: use `WithDeferredReply`

O LLM do agente pode encerrar o turno sem responder (limite de passos, erro,
conversa travada no programado). Configure o gancho que sempre roda no fim do turno:

```go
agent.New(agent.WithDeferredReply(agent.ReplyIfMissing(
    func(ctx context.Context, o agent.TurnOutcome) ([]message.Message, error) {
        return []message.Message{{Key: "info.retry"}}, nil
    })))
```

`ReplyAlways` recebe sempre o resultado (e pode completar ou substituir a resposta
do modelo); `ReplyIfMissing` só age quando o turno terminou sem resposta. Sem o
gancho, a lib cai na pergunta do campo atual. Depois de N falhas consecutivas do
LLM (`WithLLMFailureLimit`), a conversa fica travada no motor programado até o
fim do atendimento.

## Runtime (opcional)

```go
ing, _ := runtime.NewIngress(inQueue)                       // webhook: ing.Submit(ctx, msg)
proc, _ := runtime.NewProcessor(bot, inQueue, outQueue, locker, buffer)
del, _ := runtime.NewDeliverer(outQueue, map[gobotlib.ChannelID]gobotlib.Sender{"whatsapp": sender},
    runtime.WithDeadLetter(dlq))
go proc.Run(ctx)   // goroutines só existem dentro de Run(ctx) e acabam com o contexto
go del.Run(ctx)
```

Debounce: 5 s para a primeira mensagem de uma conversa sem sessão ativa e 2 s para
as demais; as janelas nunca se somam (o vencimento é `max(vencimento atual,
chegada + 2 s)`) e há um teto opcional (`WithDebounceMax`). O lote vencido é
processado como **um** turno.

## Como escrever um adaptador

Os adaptadores (Redis, Postgres, WhatsApp…) ficam fora desta lib e só implementam
as portas: `SessionStore`, `HistoryStore`, `ConversationLog`, `SubmissionSink`,
`Sender`, `Inbox`, `decision.DecisionModel`, `llm.Model` e, para o runtime,
`runtime.Queue`, `runtime.Locker` e `runtime.Buffer`.

1. Implemente a interface lendo o contrato no godoc da porta.
2. Rode a suíte de contrato contra a sua implementação:

```go
func TestContract(t *testing.T) {
    gobotlibtest.RunSessionStoreContract(t, func(c *gobotlibtest.FakeClock) gobotlib.SessionStore {
        return novoStore(c) // se o seu TTL é do servidor, passe gobotlibtest.ContractOptions{SkipTTL: true}
    })
}
```

3. Erros transitórios (rate limit, 5xx, timeout) devem implementar `Retryable`
   (`gobotlib.MarkRetryable(err)`): o `Deliverer` só reenvia esses.
4. `Queue.PublishUnique` só retorna sucesso depois da gravação durável; a deduplicação
   é por `canal:id_da_mensagem`.
5. Nunca coloque dados do usuário em logs, métricas ou nos registros de auditoria.

## Testar um fluxo

```go
h, kit, _ := gobotlibtest.NewCadastroHarness(t, guided.New()) // ou monte o seu Kit/Bot
kit.Decisions.On("rota").Choose("responder_campo", 0.97)
kit.Decisions.On("extrai_nome").Extract("Maria", 0.97)
kit.Decisions.On("confirma_nome").Yes(0.97)
h.User("Maria").ExpectDraft("nome", "Maria").ExpectMessage("ask.email")
h.Confirm().ExpectSubmissions(1)
```

O relógio é `gobotlibtest.FakeClock` (`Advance`, `BlockUntil`); nenhum teste usa
rede, relógio real ou aleatoriedade.

## Traces (OpenTelemetry)

A raiz só conhece a porta `telemetry.Tracer` (sem dependências). O adaptador pronto fica no
módulo `adapters/otel` (`go get github.com/np-d/gobotlib/adapters/otel`), com o único `require` do OTel:

```go
tr, err := otel.New(otel.WithTracerProvider(tp))                  // produção
// tr, err := otel.New(otel.WithTracerProvider(tp), otel.WithDebug()) // debug
bot, err := gobotlib.New(store, gobotlib.WithTracer(tr), ...)

ing, _ := runtime.NewIngress(inQueue, runtime.WithIngressTracer(tr))
proc, _ := runtime.NewProcessor(bot, inQueue, outQueue, locker, buffer, runtime.WithTracer(tr))
del, _ := runtime.NewDeliverer(outQueue, senders, runtime.WithDelivererTracer(tr))
```

- Um span por turno (`gobotlib.handle`) com filhos para sessão, passo do motor, decisão (`decision.ask`,
  um por papel), LLM (`llm.next`), ferramenta (`tool.call`) e envio (`submission.submit`); no runtime,
  `runtime.ingress`, `runtime.process_batch` e `runtime.deliver`. O `traceparent` viaja em `Envelope.Meta`,
  então o mesmo trace atravessa Ingress, Processor e Deliverer.
- Produção: só metadados. Texto do usuário, valores de campos e argumentos de ferramentas **nunca** saem;
  de erros sai só o tipo.
- `WithDebug` acrescenta faixas, nomes de campos e mensagens de erro; `WithDebugValues` (exige `WithDebug`)
  libera também os valores. O adaptador nunca usa o provider ou o propagador globais do OTel.
- Sem `WithTracer` vale o no-op. Amostragem fica com o SDK da aplicação. Não há adaptador de logs: a lib
  devolve erros e eventos (`Result.Events`, hooks) e a aplicação decide o que fazer.

## Desenvolvimento

```
go build ./... && go vet ./... && gofmt -l . && go test -cover ./...
```

O adaptador OTel é outro módulo: `cd adapters/otel && go test ./...`.

`go test -race` exige cgo (gcc). Rode-o em um ambiente com compilador C.
