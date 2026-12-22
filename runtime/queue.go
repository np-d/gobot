// Package runtime implementa o processamento assíncrono opcional (seção 5.7):
// Ingress, Processor (com debounce e lock por conversa) e Deliverer, sobre as
// portas Queue, Locker e Buffer. A lib não sabe qual tecnologia está por trás.
//
// O pacote não inicia goroutines fora de Run(ctx) (Processor e Deliverer), e
// elas terminam com o contexto. A aplicação pode não usar o runtime e chamar
// Bot.Handle diretamente; nesse caso ordem por conversa e debounce são dela.
package runtime

import (
	"context"
	"time"
)

// Queue é a fila durável. Implementada por adaptadores (ex.: redisstore).
//
// Contrato (RunQueueContract):
//   - PublishUnique grava de forma durável e deduplicada por dedupKey; devolve
//     false (sem erro) se já havia sido recebida. O retorno sem erro significa
//     gravação durável: no adaptador Redis, isso é XADD atômico com a
//     deduplicação seguido de WAITAOF 1 0. É o que permite ao webhook responder
//     200 sem risco de perder a mensagem.
//   - Publish grava de forma durável, sem deduplicação.
//   - Consume entrega cada envelope a algum consumidor. Retorno nil do handler
//     é o ack; erro, ou nenhum retorno antes de o consumidor cair, causa
//     reentrega. NÃO garante ordem, nem por partição: a ordem dentro da
//     conversa vem do Locker + Buffer. Consume bloqueia até o contexto ser
//     cancelado e então retorna.
//   - partitionKey é uma dica de distribuição e pode ser ignorada.
//
// O payload é o resultado de Envelope.Encode; ao consumir, o adaptador chama
// DecodeEnvelope e preenche Envelope.ID com o ID da fila.
type Queue interface {
	// PublishUnique grava de forma durável e deduplicada; false = já recebida.
	PublishUnique(ctx context.Context, dedupKey, partitionKey string, payload []byte) (bool, error)
	// Publish grava de forma durável, sem deduplicação.
	Publish(ctx context.Context, partitionKey string, payload []byte) error
	// Consume entrega cada envelope a algum consumidor até o contexto acabar.
	Consume(ctx context.Context, h func(context.Context, Envelope) error) error
}

// Locker é o lock exclusivo por chave (a chave da conversa).
//
// Contrato (RunLockerContract): TryLock não bloqueia: devolve ok=false se a
// chave já está travada. O lock expira sozinho pelo TTL se o processo morrer.
// unlock só libera o lock do próprio dono: se o lock já expirou e foi tomado
// por outro, unlock não o libera.
type Locker interface {
	// TryLock tenta travar a chave por até ttl.
	TryLock(ctx context.Context, key string, ttl time.Duration) (unlock func(context.Context) error, ok bool, err error)
}

// PendingBatch descreve o lote pendente de uma conversa no Buffer.
type PendingBatch struct {
	// DueAt é o vencimento atual do lote.
	DueAt time.Time
	// FirstAt é a chegada (Envelope.ReceivedAt) da primeira mensagem do lote.
	FirstAt time.Time
	// Count é o número de envelopes pendentes.
	Count int
}

// Buffer acumula as mensagens de cada conversa durante o debounce, na ordem de
// chegada, com vencimento. É compartilhado entre instâncias.
//
// Contrato (RunBufferContract):
//   - Add guarda o envelope na ordem de chegada e só estende o vencimento da
//     conversa: o vencimento passa a ser max(atual, dueAt), nunca antecipa.
//   - Pending informa o lote pendente (ok=false se não há).
//   - Due devolve as conversas com vencimento <= now (no máximo limit),
//     ordenadas por vencimento.
//   - Drain remove o lote da lista de pendentes e o devolve em ordem, mas NÃO
//     o perde: o lote fica "em processamento" até Ack. Drain remove a conversa
//     de Due.
//   - Ack confirma o lote drenado e o descarta de vez.
//   - Restore devolve o lote drenado e não confirmado ao buffer, à frente das
//     mensagens que chegaram depois (a ordem de chegada é preservada) e já
//     vencido. O adaptador deve também restaurar sozinho um lote não confirmado
//     depois de um prazo (queda do processo entre Drain e Ack); isso é o limite
//     do contrato: sem essa recuperação, um crash entre Drain e Ack perderia o
//     lote.
//   - Drain de uma conversa sem lote devolve lista vazia.
//
// Se o processo cair entre Drain e a publicação das respostas, a idempotência
// do Bot (LastMessageID / PendingReplies) evita resposta duplicada.
type Buffer interface {
	// Add acrescenta o envelope e estende o vencimento da conversa.
	Add(ctx context.Context, conversationKey string, env Envelope, dueAt time.Time) error
	// Pending informa o lote pendente da conversa.
	Pending(ctx context.Context, conversationKey string) (PendingBatch, bool, error)
	// Due devolve as conversas vencidas.
	Due(ctx context.Context, now time.Time, limit int) ([]string, error)
	// Drain remove e devolve o lote da conversa, em ordem, mantendo-o em processamento.
	Drain(ctx context.Context, conversationKey string) ([]Envelope, error)
	// Ack confirma o lote drenado.
	Ack(ctx context.Context, conversationKey string) error
	// Restore devolve o lote não confirmado ao início do buffer, já vencido.
	Restore(ctx context.Context, conversationKey string) error
}

// Clock é o relógio do runtime, com timer. O fake de gobotlibtest permite
// avançar o tempo nos testes.
type Clock interface {
	// Now devolve a hora atual.
	Now() time.Time
	// After devolve um canal que recebe a hora depois de d.
	After(d time.Duration) <-chan time.Time
}

// SystemClock é o Clock do relógio real.
type SystemClock struct{}

// Now implementa Clock.
func (SystemClock) Now() time.Time { return time.Now() }

// After implementa Clock.
func (SystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
