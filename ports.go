package gobotlib

import (
	"context"
	"time"
)

// SessionStore guarda as sessões. Implementada por adaptadores (ex.: redisstore).
//
// Contrato (coberto por gobotlibtest.RunSessionStoreContract):
//   - Get devolve ok=false quando a sessão não existe ou expirou.
//   - Save usa concorrência otimista: grava se a versão armazenada for igual a
//     s.Version (ou se não houver sessão e s.Version for 0); caso contrário
//     devolve ErrVersionConflict. Em sucesso, grava com Version+1, atualiza
//     s.Version e renova o TTL.
//   - Delete é idempotente.
//   - O valor devolvido por Get é uma cópia: alterá-lo não altera o armazenado.
type SessionStore interface {
	// Get lê a sessão da conversa.
	Get(ctx context.Context, conversationKey string) (s Session, ok bool, err error)
	// Save grava a sessão com controle de versão e TTL.
	Save(ctx context.Context, s *Session, ttl time.Duration) error
	// Delete apaga a sessão.
	Delete(ctx context.Context, conversationKey string) error
}

// HistoryStore guarda o histórico recente, usado como contexto dos modelos.
// Nunca é fonte dos dados do form.
//
// Contrato (RunHistoryStoreContract): Append é idempotente por Entry.ID dentro
// da conversa; Recent devolve até n entradas, da mais antiga para a mais nova.
type HistoryStore interface {
	// Append acrescenta a entrada ao histórico da conversa.
	Append(ctx context.Context, conversationKey string, e Entry) error
	// Recent devolve as últimas n entradas, em ordem cronológica.
	Recent(ctx context.Context, conversationKey string, n int) ([]Entry, error)
}

// ConversationLog é o registro permanente de toda mensagem recebida e de toda
// resposta gerada, gravado conforme a conversa acontece.
//
// Contrato (RunConversationLogContract): Append é idempotente por Entry.ID.
// Uma falha do ConversationLog é registrada e reportada por hook, mas não
// impede a resposta ao usuário.
type ConversationLog interface {
	// Append grava a entrada de forma idempotente.
	Append(ctx context.Context, e Entry) error
}

// SubmissionSink recebe o form confirmado.
//
// Contrato (RunSubmissionSinkContract): Submit é idempotente por
// Submission.SessionID. Receber o mesmo SessionID de novo não grava de novo e
// devolve nil ("já gravado"). Isso cobre reprocessamentos e cliques duplicados
// no botão de confirmação (seção 9.3).
type SubmissionSink interface {
	// Submit grava o form confirmado.
	Submit(ctx context.Context, sub Submission) error
}

// Capabilities descreve o que o canal suporta; catálogo e motores degradam
// para texto quando um recurso não existe.
type Capabilities struct {
	Buttons   bool
	Lists     bool
	Templates bool
	Media     bool
	// MaxTextLen é o limite de caracteres de um texto; 0 = sem limite.
	MaxTextLen int
}

// Sender envia mensagens por um canal.
//
// Contrato (RunSenderContract): Send respeita o contexto; erros transitórios
// (rate limit, 5xx) implementam Retryable; Capabilities é estável.
type Sender interface {
	// Send entrega a mensagem pelo canal.
	Send(ctx context.Context, out OutboundMessage) error
	// Capabilities informa os recursos do canal.
	Capabilities() Capabilities
}

// Inbox recebe mensagens normalizadas. É implementada por runtime.Ingress
// (assíncrono) ou pela própria aplicação (síncrono).
type Inbox interface {
	// Submit entrega a mensagem ao processamento.
	Submit(ctx context.Context, in InboundMessage) error
}
