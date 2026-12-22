package whatsapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/telemetry"
)

// SenderOption configura o Sender.
type SenderOption func(*Sender)

// WithAccessToken define o token de acesso (obrigatório).
func WithAccessToken(token string) SenderOption { return func(s *Sender) { s.token = token } }

// WithPhoneNumberID define o ID do número de telefone da conta (obrigatório);
// vira o AccountID das mensagens e o caminho da chamada.
func WithPhoneNumberID(id string) SenderOption { return func(s *Sender) { s.phoneID = id } }

// WithAPIVersion define a versão da Graph API (padrão DefaultAPIVersion).
func WithAPIVersion(v string) SenderOption { return func(s *Sender) { s.version = v } }

// WithBaseURL define a URL base da Graph API (padrão https://graph.facebook.com).
// Útil para apontar a um servidor de teste.
func WithBaseURL(u string) SenderOption { return func(s *Sender) { s.baseURL = u } }

// WithHTTPClient define o cliente HTTP, e com ele o timeout (padrão: 15 s).
func WithHTTPClient(c *http.Client) SenderOption { return func(s *Sender) { s.client = c } }

// WithTemplateLanguage define o idioma dos templates (padrão "pt_BR").
func WithTemplateLanguage(code string) SenderOption { return func(s *Sender) { s.language = code } }

// WithListLabel define o texto do botão que abre uma lista (padrão "Opções";
// no máximo 20 caracteres).
func WithListLabel(label string) SenderOption { return func(s *Sender) { s.listLabel = label } }

// Sender implementa gobotlib.Sender para a WhatsApp Cloud API.
type Sender struct {
	token, phoneID, version, baseURL, language, listLabel string
	client                                                *http.Client
}

// NewSender cria o Sender. Devolve ErrInvalidConfig se faltar token ou ID do
// número, ou se a URL base for inválida.
func NewSender(opts ...SenderOption) (*Sender, error) {
	s := &Sender{
		version: DefaultAPIVersion, baseURL: "https://graph.facebook.com", language: "pt_BR",
		listLabel: "Opções", client: &http.Client{Timeout: 15 * time.Second},
	}
	for _, o := range opts {
		o(s)
	}
	switch {
	case s.token == "":
		return nil, fmt.Errorf("%w: WithAccessToken é obrigatório", gobotlib.ErrInvalidConfig)
	case s.phoneID == "":
		return nil, fmt.Errorf("%w: WithPhoneNumberID é obrigatório", gobotlib.ErrInvalidConfig)
	case s.version == "" || s.language == "" || s.client == nil:
		return nil, fmt.Errorf("%w: versão, idioma e cliente HTTP não podem ser vazios", gobotlib.ErrInvalidConfig)
	case s.listLabel == "" || runes(s.listLabel) > maxListLabel:
		return nil, fmt.Errorf("%w: o rótulo da lista deve ter de 1 a %d caracteres", gobotlib.ErrInvalidConfig, maxListLabel)
	}
	u, err := url.Parse(s.baseURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("%w: URL base inválida", gobotlib.ErrInvalidConfig)
	}
	s.baseURL = strings.TrimRight(s.baseURL, "/")
	return s, nil
}

// Capabilities implementa gobotlib.Sender. O WhatsApp sempre suporta botões,
// listas e templates, com texto de até 4096 caracteres.
func (s *Sender) Capabilities() gobotlib.Capabilities {
	return gobotlib.Capabilities{Buttons: true, Lists: true, Templates: true, Media: true, MaxTextLen: MaxTextLen}
}

// Send implementa gobotlib.Sender. Um texto maior que 4096 caracteres é enviado
// em várias mensagens, cortadas em parágrafo, linha ou palavra.
func (s *Sender) Send(ctx context.Context, out gobotlib.OutboundMessage) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("whatsapp: enviar: %w", err)
	}
	reqs, kind, err := s.build(out)
	if err != nil {
		return err
	}
	ctx, span := telemetry.Start(ctx, "whatsapp.send", telemetry.String("kind", kind), telemetry.Int("messages", len(reqs)))
	defer span.End()
	for _, r := range reqs {
		if err := s.post(ctx, span, r); err != nil {
			span.RecordError(err)
			return err
		}
	}
	return nil
}

func (s *Sender) post(ctx context.Context, span telemetry.Span, body map[string]any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return fmt.Errorf("whatsapp: serializar mensagem: %w", err)
	}
	endpoint := s.baseURL + "/" + s.version + "/" + s.phoneID + "/messages"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("whatsapp: montar requisição: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // o url.Error repete a URL; só a causa interessa
		}
		e := fmt.Errorf("whatsapp: enviar: %w", err)
		if ctx.Err() != nil {
			return e
		}
		return gobotlib.MarkRetryable(e)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	span.SetAttributes(telemetry.Int("http.status", resp.StatusCode))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	ae := &APIError{Status: resp.StatusCode}
	var env struct {
		Error struct {
			Code    int `json:"code"`
			Subcode int `json:"error_subcode"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil {
		ae.Code, ae.Subcode = env.Error.Code, env.Error.Subcode
	}
	span.SetAttributes(telemetry.Int("whatsapp.error_code", ae.Code))
	return ae
}

var _ gobotlib.Sender = (*Sender)(nil)
