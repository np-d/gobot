// Package openrouter é o adaptador pronto da gobotlib para o OpenRouter, sobre
// o SDK oficial (github.com/OpenRouterTeam/go-sdk, em beta: fixe a versão).
// Vive em módulo próprio para que a raiz da lib continue sem dependências.
//
// Um único Client implementa duas portas:
//
//   - llm.Model: o agente com tool calling (Next faz uma chamada por vez; a
//     execução das ferramentas é sempre do domínio);
//   - decision.DecisionModel: saídas estruturadas (JSON Schema estrito) para
//     as perguntas Noul, Choice, Score e Extract.
//
// Uso:
//
//	c, err := openrouter.New(
//	    openrouter.WithAPIKey(key),
//	    openrouter.WithChatModel("anthropic/claude-sonnet-5-5"),
//	    openrouter.WithDecisionModel("anthropic/claude-haiku-5-5"))
//
// O adaptador só traduz: não aplica faixas de confiança, não escolhe ações e
// nunca grava dado do form. Falha fechada: resposta fora do esquema, tipo
// errado ou probabilidade inválida viram Answer.Refused, nunca um "sim".
//
// Privacidade: o texto do usuário só vai ao modelo, nunca a erros, spans de
// nível Always ou logs. O SDK inclui o corpo da resposta de erro em
// APIError.Error(); o adaptador nunca repassa essa mensagem, só o status HTTP.
// O TraceID do pedido de decisão não é enviado ao provedor.
package openrouter

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	sdk "github.com/OpenRouterTeam/go-sdk"
	"github.com/OpenRouterTeam/go-sdk/models/sdkerrors"
	"github.com/OpenRouterTeam/go-sdk/retry"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/llm"
)

// Client é o cliente OpenRouter. É seguro para uso concorrente.
type Client struct {
	sdk           *sdk.OpenRouter
	chatModel     string
	decisionModel string
	chatTemp      *float64
	decisionTemp  float64
	maxTokens     int64
}

// Option configura o Client.
type Option func(*settings)

type settings struct {
	apiKey        string
	baseURL       string
	httpClient    *http.Client
	chatModel     string
	decisionModel string
	chatTemp      *float64
	decisionTemp  float64
	maxTokens     int64
}

// WithAPIKey define a chave da API (obrigatória; o adaptador nunca lê o ambiente).
func WithAPIKey(key string) Option { return func(s *settings) { s.apiKey = key } }

// WithBaseURL define a URL base da API (padrão: a do SDK, https://openrouter.ai/api/v1).
// Útil para apontar a um servidor de teste.
func WithBaseURL(u string) Option { return func(s *settings) { s.baseURL = u } }

// WithHTTPClient define o cliente HTTP e, com ele, o timeout (padrão: 60 s).
func WithHTTPClient(c *http.Client) Option { return func(s *settings) { s.httpClient = c } }

// WithChatModel define o modelo do agente (llm.Model); ModelRequest não carrega modelo.
func WithChatModel(model string) Option { return func(s *settings) { s.chatModel = model } }

// WithDecisionModel define o modelo de decisão usado quando decision.Request.Model vem vazio.
func WithDecisionModel(model string) Option { return func(s *settings) { s.decisionModel = model } }

// WithChatTemperature define a temperatura do agente (padrão: a do modelo).
func WithChatTemperature(t float64) Option { return func(s *settings) { s.chatTemp = &t } }

// WithDecisionTemperature define a temperatura das decisões (padrão 0).
func WithDecisionTemperature(t float64) Option { return func(s *settings) { s.decisionTemp = t } }

// WithMaxTokens limita os tokens de saída de cada chamada (padrão: sem limite).
func WithMaxTokens(n int64) Option { return func(s *settings) { s.maxTokens = n } }

// New cria o Client. Devolve ErrInvalidConfig sem chave de API, com URL base
// inválida ou com valores fora da faixa. Os retries internos do SDK ficam
// desligados: quem repete é o runtime, pelos erros Retryable.
func New(opts ...Option) (*Client, error) {
	s := settings{httpClient: &http.Client{Timeout: 60 * time.Second}}
	for _, o := range opts {
		o(&s)
	}
	switch {
	case s.apiKey == "":
		return nil, fmt.Errorf("%w: WithAPIKey é obrigatório", gobotlib.ErrInvalidConfig)
	case s.httpClient == nil:
		return nil, fmt.Errorf("%w: cliente HTTP nulo", gobotlib.ErrInvalidConfig)
	case s.maxTokens < 0:
		return nil, fmt.Errorf("%w: limite de tokens negativo", gobotlib.ErrInvalidConfig)
	case s.decisionTemp < 0 || s.decisionTemp > 2 || (s.chatTemp != nil && (*s.chatTemp < 0 || *s.chatTemp > 2)):
		return nil, fmt.Errorf("%w: temperatura fora de [0, 2]", gobotlib.ErrInvalidConfig)
	}
	sdkOpts := []sdk.SDKOption{
		sdk.WithSecurity(s.apiKey),
		sdk.WithClient(s.httpClient),
		sdk.WithRetryConfig(retry.Config{Strategy: "none"}),
	}
	if s.baseURL != "" {
		u, err := url.Parse(s.baseURL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
			return nil, fmt.Errorf("%w: URL base inválida", gobotlib.ErrInvalidConfig)
		}
		sdkOpts = append(sdkOpts, sdk.WithServerURL(strings.TrimRight(s.baseURL, "/")))
	}
	return &Client{
		sdk: sdk.New(sdkOpts...), chatModel: s.chatModel, decisionModel: s.decisionModel,
		chatTemp: s.chatTemp, decisionTemp: s.decisionTemp, maxTokens: s.maxTokens,
	}, nil
}

// APIError é um erro HTTP do OpenRouter. Guarda só o status: o corpo da
// resposta pode ecoar texto do usuário e nunca é copiado.
type APIError struct{ Status int }

// Error implementa error.
func (e *APIError) Error() string {
	return fmt.Sprintf("openrouter: erro da API (status %d)", e.Status)
}

// Retryable implementa gobotlib.Retryable: 408, 429 e 5xx.
func (e *APIError) Retryable() bool { return e.Status == 408 || e.Status == 429 || e.Status >= 500 }

// opaqueError é um erro desconhecido do SDK: guarda só o tipo, nunca a mensagem.
type opaqueError struct{ op, typ string }

func (e *opaqueError) Error() string { return "openrouter: " + e.op + ": falha do SDK (" + e.typ + ")" }

func is[T error](err error) bool {
	var t T
	return errors.As(err, &t)
}

// statusOf descobre o status HTTP de um erro tipado do SDK.
func statusOf(err error) (int, bool) {
	var api *sdkerrors.APIError
	if errors.As(err, &api) {
		return api.StatusCode, true
	}
	table := []struct {
		status int
		match  func(error) bool
	}{
		{400, is[*sdkerrors.BadRequestResponseError]}, {401, is[*sdkerrors.UnauthorizedResponseError]},
		{402, is[*sdkerrors.PaymentRequiredResponseError]}, {403, is[*sdkerrors.ForbiddenResponseError]},
		{404, is[*sdkerrors.NotFoundResponseError]}, {408, is[*sdkerrors.RequestTimeoutResponseError]},
		{413, is[*sdkerrors.PayloadTooLargeResponseError]}, {422, is[*sdkerrors.UnprocessableEntityResponseError]},
		{429, is[*sdkerrors.TooManyRequestsResponseError]}, {500, is[*sdkerrors.InternalServerResponseError]},
		{502, is[*sdkerrors.BadGatewayResponseError]}, {503, is[*sdkerrors.ServiceUnavailableResponseError]},
		{504, is[*sdkerrors.GatewayTimeoutResponseError]}, {524, is[*sdkerrors.EdgeNetworkTimeoutResponseError]},
		{529, is[*sdkerrors.ProviderOverloadedResponseError]},
	}
	for _, c := range table {
		if c.match(err) {
			return c.status, true
		}
	}
	return 0, false
}

// wrapErr converte um erro do SDK em erro nosso, sem texto do usuário.
func wrapErr(ctx context.Context, op string, err error) error {
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("openrouter: %s: %w", op, ctx.Err())
	}
	if st, ok := statusOf(err); ok {
		return fmt.Errorf("openrouter: %s: %w", op, &APIError{Status: st})
	}
	var ne net.Error
	var ue *url.Error
	switch {
	case errors.As(err, &ue):
		return gobotlib.MarkRetryable(fmt.Errorf("openrouter: %s: %w", op, ue.Err))
	case errors.As(err, &ne), errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF), errors.Is(err, context.DeadlineExceeded):
		return gobotlib.MarkRetryable(fmt.Errorf("openrouter: %s: %w", op, errors.Unwrap(err)))
	}
	return &opaqueError{op: op, typ: fmt.Sprintf("%T", err)}
}

var (
	_ llm.Model              = (*Client)(nil)
	_ decision.DecisionModel = (*Client)(nil)
)
