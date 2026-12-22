package whatsapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/telemetry"
)

// Status é a atualização de entrega de uma mensagem enviada (sent, delivered,
// read ou failed). Não carrega o telefone do destinatário.
type Status struct {
	// MessageID é o wamid da mensagem enviada.
	MessageID string
	// State é "sent", "delivered", "read" ou "failed".
	State string
	At    time.Time
	// ErrorCode é o código de erro da Meta em "failed" (0 nos demais).
	ErrorCode int
}

// WebhookOption configura o Webhook.
type WebhookOption func(*Webhook)

// WithVerifyToken define o token de verificação do GET de configuração (obrigatório).
func WithVerifyToken(t string) WebhookOption { return func(w *Webhook) { w.verifyToken = t } }

// WithAppSecret define o segredo do app, chave do HMAC da assinatura (obrigatório).
func WithAppSecret(s string) WebhookOption { return func(w *Webhook) { w.appSecret = s } }

// WithStatusHandler registra o callback dos status de entrega. Sem ele, os
// status são aceitos e descartados. Erros do callback não afetam a resposta.
func WithStatusHandler(f func(context.Context, Status)) WebhookOption {
	return func(w *Webhook) { w.onStatus = f }
}

// WithErrorHandler registra o callback de erros que não derrubam a resposta
// (mensagem rejeitada pelo Inbox sem ser transitória, payload sem mensagens
// válidas). Os erros nunca contêm texto do usuário.
func WithErrorHandler(f func(context.Context, error)) WebhookOption {
	return func(w *Webhook) { w.onError = f }
}

// WithMaxBodyBytes define o limite do corpo (padrão 3 MB, o máximo da Meta).
func WithMaxBodyBytes(n int64) WebhookOption { return func(w *Webhook) { w.maxBody = n } }

// Webhook é o http.Handler do webhook da WhatsApp Cloud API.
type Webhook struct {
	inbox       gobotlib.Inbox
	verifyToken string
	appSecret   string
	maxBody     int64
	onStatus    func(context.Context, Status)
	onError     func(context.Context, error)
}

// NewWebhook cria o handler. O inbox recebe cada mensagem convertida.
func NewWebhook(inbox gobotlib.Inbox, opts ...WebhookOption) (*Webhook, error) {
	w := &Webhook{inbox: inbox, maxBody: 3 << 20}
	for _, o := range opts {
		o(w)
	}
	switch {
	case inbox == nil:
		return nil, fmt.Errorf("%w: webhook sem Inbox", gobotlib.ErrInvalidConfig)
	case w.verifyToken == "":
		return nil, fmt.Errorf("%w: WithVerifyToken é obrigatório", gobotlib.ErrInvalidConfig)
	case w.appSecret == "":
		return nil, fmt.Errorf("%w: WithAppSecret é obrigatório", gobotlib.ErrInvalidConfig)
	case w.maxBody <= 0:
		return nil, fmt.Errorf("%w: limite do corpo deve ser positivo", gobotlib.ErrInvalidConfig)
	}
	return w, nil
}

// ServeHTTP implementa http.Handler.
//
// GET responde ao desafio de verificação. POST valida a assinatura antes de
// ler o JSON e entrega as mensagens ao Inbox. Responde 200 quando o payload foi
// aceito (inclusive o que não tem mensagens ou tem mensagens que o Inbox
// rejeitou de forma definitiva, para a Meta não reenviar para sempre); 503 se o
// Inbox falhou de forma transitória (a Meta reenvia, e a deduplicação cobre as
// mensagens que já tinham entrado); 401 para assinatura inválida.
func (w *Webhook) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		w.verify(rw, r)
	case http.MethodPost:
		w.receive(rw, r)
	default:
		rw.Header().Set("Allow", "GET, POST")
		http.Error(rw, "método não permitido", http.StatusMethodNotAllowed)
	}
}

func (w *Webhook) verify(rw http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tok := q.Get("hub.verify_token")
	if q.Get("hub.mode") != "subscribe" || subtle.ConstantTimeCompare([]byte(tok), []byte(w.verifyToken)) != 1 {
		http.Error(rw, "verificação recusada", http.StatusForbidden)
		return
	}
	rw.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(rw, q.Get("hub.challenge"))
}

func (w *Webhook) validSignature(header string, body []byte) bool {
	sig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(sig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(w.appSecret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

func (w *Webhook) fail(ctx context.Context, err error) {
	if w.onError != nil {
		w.onError(ctx, err)
	}
}

func (w *Webhook) receive(rw http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(rw, r.Body, w.maxBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(rw, "corpo grande demais", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(rw, "falha ao ler o corpo", http.StatusBadRequest)
		return
	}
	if !w.validSignature(r.Header.Get("X-Hub-Signature-256"), body) {
		http.Error(rw, "assinatura inválida", http.StatusUnauthorized)
		return
	}
	ctx, span := telemetry.Start(r.Context(), "whatsapp.webhook")
	defer span.End()
	msgs, statuses, err := Parse(body)
	if err != nil {
		// Payload assinado mas ilegível: responder 200 evita reentrega infinita.
		span.RecordError(err)
		w.fail(ctx, err)
		rw.WriteHeader(http.StatusOK)
		return
	}
	span.SetAttributes(telemetry.Int("messages", len(msgs)), telemetry.Int("statuses", len(statuses)))
	if w.onStatus != nil {
		for _, st := range statuses {
			w.onStatus(ctx, st)
		}
	}
	retry := false
	for _, in := range msgs {
		if err := w.inbox.Submit(ctx, in); err != nil {
			span.RecordError(err)
			if gobotlib.IsRetryable(err) {
				retry = true
				continue
			}
			w.fail(ctx, fmt.Errorf("whatsapp: mensagem rejeitada pelo Inbox: %w", err))
		}
	}
	if retry {
		http.Error(rw, "indisponível", http.StatusServiceUnavailable)
		return
	}
	rw.WriteHeader(http.StatusOK)
}

// ---- conversão do payload ----

type payload struct {
	Entry []struct {
		Changes []struct {
			Value struct {
				Metadata struct {
					PhoneNumberID string `json:"phone_number_id"`
				} `json:"metadata"`
				Contacts []struct {
					WaID    string `json:"wa_id"`
					Profile struct {
						Name string `json:"name"`
					} `json:"profile"`
				} `json:"contacts"`
				Messages []rawMessage `json:"messages"`
				Statuses []rawStatus  `json:"statuses"`
			} `json:"value"`
		} `json:"changes"`
	} `json:"entry"`
}

type rawMedia struct {
	ID       string `json:"id"`
	MIME     string `json:"mime_type"`
	Caption  string `json:"caption"`
	Filename string `json:"filename"`
}

type rawMessage struct {
	From      string `json:"from"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Context   struct {
		ID string `json:"id"`
	} `json:"context"`
	Text struct {
		Body string `json:"body"`
	} `json:"text"`
	Interactive struct {
		Type        string                     `json:"type"`
		ButtonReply struct{ ID, Title string } `json:"button_reply"`
		ListReply   struct{ ID, Title string } `json:"list_reply"`
	} `json:"interactive"`
	Button struct {
		Payload string `json:"payload"`
		Text    string `json:"text"`
	} `json:"button"`
	Image    *rawMedia         `json:"image"`
	Video    *rawMedia         `json:"video"`
	Audio    *rawMedia         `json:"audio"`
	Document *rawMedia         `json:"document"`
	Sticker  *rawMedia         `json:"sticker"`
	Errors   []json.RawMessage `json:"errors"`
}

type rawStatus struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Timestamp string `json:"timestamp"`
	Errors    []struct {
		Code int `json:"code"`
	} `json:"errors"`
}

func unixTime(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// Parse converte o corpo de um webhook da Cloud API nas mensagens e status que
// ele contém. Reações e mensagens de sistema são ignoradas; conteúdos que a lib
// não entende viram gobotlib.Unsupported só com o tipo (nunca o conteúdo).
// Exportada para a aplicação que valida a assinatura por conta própria.
func Parse(body []byte) ([]gobotlib.InboundMessage, []Status, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, nil, fmt.Errorf("whatsapp: payload do webhook inválido: %w", err)
	}
	var msgs []gobotlib.InboundMessage
	var sts []Status
	for _, e := range p.Entry {
		for _, c := range e.Changes {
			v := c.Value
			names := map[string]string{}
			for _, ct := range v.Contacts {
				names[ct.WaID] = ct.Profile.Name
			}
			for _, m := range v.Messages {
				content, ok := convert(m)
				if !ok || m.ID == "" || m.From == "" {
					continue
				}
				msgs = append(msgs, gobotlib.InboundMessage{
					ID: m.ID, Channel: Channel, AccountID: v.Metadata.PhoneNumberID,
					From:      gobotlib.Participant{ID: m.From, Name: names[m.From]},
					Timestamp: unixTime(m.Timestamp), Content: content, ReplyToID: m.Context.ID,
				})
			}
			for _, s := range v.Statuses {
				st := Status{MessageID: s.ID, State: s.Status, At: unixTime(s.Timestamp)}
				if len(s.Errors) > 0 {
					st.ErrorCode = s.Errors[0].Code
				}
				sts = append(sts, st)
			}
		}
	}
	return msgs, sts, nil
}

func convert(m rawMessage) (gobotlib.Content, bool) {
	if len(m.Errors) > 0 {
		// Ex.: erro 131000 em cliques vindos do WhatsApp Web; o conteúdo se perdeu.
		return gobotlib.Unsupported{Detail: "payload com erro (" + m.Type + ")"}, true
	}
	switch m.Type {
	case "text":
		return gobotlib.Text{Body: m.Text.Body}, true
	case "interactive":
		switch m.Interactive.Type {
		case "button_reply":
			return gobotlib.ButtonReply{ID: m.Interactive.ButtonReply.ID, Title: m.Interactive.ButtonReply.Title}, true
		case "list_reply":
			return gobotlib.ListReply{ID: m.Interactive.ListReply.ID, Title: m.Interactive.ListReply.Title}, true
		}
		return gobotlib.Unsupported{Detail: "interactive " + m.Interactive.Type}, true
	case "button": // quick reply de template
		return gobotlib.ButtonReply{ID: m.Button.Payload, Title: m.Button.Text}, true
	case "image", "video", "audio", "document", "sticker":
		var md *rawMedia
		switch m.Type {
		case "image":
			md = m.Image
		case "video":
			md = m.Video
		case "audio":
			md = m.Audio
		case "document":
			md = m.Document
		default:
			md = m.Sticker
		}
		if md == nil || md.ID == "" {
			return gobotlib.Unsupported{Detail: m.Type}, true
		}
		return gobotlib.Media{MediaID: md.ID, MIME: md.MIME, Caption: md.Caption}, true
	case "reaction", "system", "":
		return nil, false
	}
	return gobotlib.Unsupported{Detail: m.Type}, true
}

var _ http.Handler = (*Webhook)(nil)
