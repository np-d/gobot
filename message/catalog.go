// Package message implementa o catálogo de mensagens (seção 11.3): chaves com
// texto e modos Fixed, Tailored e Locked.
package message

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/np-d/gobotlib/internal/domain"
)

// Mode define se uma mensagem pode ser reescrita pelo LLM.
type Mode int

// Modos de mensagem.
const (
	// Fixed: template renderizado por código.
	Fixed Mode = iota
	// Tailored: reescrita pelo LLM, com as duas travas da seção 11.3.
	Tailored
	// Locked: nunca é reescrita, mesmo se pedirem Tailored. Típica de resumo
	// de confirmação, protocolo final e textos legais.
	Locked
)

// String devolve o nome do modo.
func (m Mode) String() string {
	switch m {
	case Fixed:
		return "fixed"
	case Tailored:
		return "tailored"
	}
	return "locked"
}

// Message é uma resposta produzida por um motor, antes da renderização.
type Message struct {
	// Key é a chave do catálogo ("ask.email"). Vazia quando Text está preenchido.
	Key    string
	Params map[string]string
	Mode   Mode
	// Text é um texto já pronto (ex.: resposta do LLM). Usado quando Key é vazia.
	Text    string
	Buttons []domain.Button
}

// Ask cria uma mensagem Fixed do catálogo.
func Ask(key string, params map[string]string) Message {
	return Message{Key: key, Params: params}
}

// Free cria uma mensagem de texto livre (não passa pelo catálogo).
func Free(text string) Message { return Message{Text: text, Mode: Locked} }

// Rewriter reescreve o texto fixo de uma mensagem Tailored. Devolve ok=false
// quando alguma trava falha; nesse caso vale o texto fixo.
type Rewriter interface {
	// Rewrite tenta reescrever o texto fixo da mensagem.
	Rewrite(ctx context.Context, m Message, fixed string) (text string, ok bool)
}

// Catalog guarda os textos das mensagens por chave.
type Catalog struct {
	mu       sync.RWMutex
	entries  map[string]string
	rewriter Rewriter
}

// CatalogOption configura o catálogo.
type CatalogOption func(*catalogConfig)

type catalogConfig struct {
	noDefaults bool
	rewriter   Rewriter
	entries    map[string]string
}

// WithEntries acrescenta (ou substitui) textos do catálogo.
func WithEntries(entries map[string]string) CatalogOption {
	return func(c *catalogConfig) {
		for k, v := range entries {
			c.entries[k] = v
		}
	}
}

// WithRewriter liga a reescrita das mensagens Tailored (ver NewTailor).
func WithRewriter(r Rewriter) CatalogOption { return func(c *catalogConfig) { c.rewriter = r } }

// WithoutDefaults não carrega os textos padrão (pt-BR) das chaves da lib.
func WithoutDefaults() CatalogOption { return func(c *catalogConfig) { c.noDefaults = true } }

// NewCatalog cria um catálogo com os textos padrão da lib (que a aplicação
// pode sobrescrever) e os textos informados.
func NewCatalog(opts ...CatalogOption) *Catalog {
	cfg := &catalogConfig{entries: map[string]string{}}
	for _, o := range opts {
		o(cfg)
	}
	c := &Catalog{entries: map[string]string{}, rewriter: cfg.rewriter}
	if !cfg.noDefaults {
		for k, v := range Defaults() {
			c.entries[k] = v
		}
	}
	for k, v := range cfg.entries {
		c.entries[k] = v
	}
	return c
}

// Set define o texto de uma chave. Chame antes de usar o catálogo.
func (c *Catalog) Set(key, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = text
}

// Has informa se a chave existe.
func (c *Catalog) Has(key string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	_, ok := c.entries[key]
	return ok
}

// Text devolve o texto bruto de uma chave, ou def se ela não existir.
func (c *Catalog) Text(key, def string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if t, ok := c.entries[key]; ok {
		return t
	}
	return def
}

// Fixed devolve o texto fixo da mensagem: o template com os parâmetros
// substituídos. Chave inexistente devolve ErrUnknownMessage.
func (c *Catalog) Fixed(m Message) (string, error) {
	if m.Key == "" {
		return m.Text, nil
	}
	c.mu.RLock()
	t, ok := c.entries[m.Key]
	c.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("%w: %q", domain.ErrUnknownMessage, m.Key)
	}
	return Expand(t, m.Params), nil
}

// Render devolve o conteúdo de saída da mensagem. Mensagens Tailored passam
// pelo Rewriter, se houver; Fixed e Locked nunca são reescritas, e qualquer
// falha na reescrita mantém o texto fixo.
func (c *Catalog) Render(ctx context.Context, m Message) (domain.OutboundContent, error) {
	text, err := c.Fixed(m)
	if err != nil {
		return nil, err
	}
	if m.Mode == Tailored && c.rewriter != nil && m.Key != "" {
		if t, ok := c.rewriter.Rewrite(ctx, m, text); ok {
			text = t
		}
	}
	if len(m.Buttons) > 0 {
		return domain.OutboundButtons{Body: text, Buttons: m.Buttons}, nil
	}
	return domain.OutboundText{Body: text}, nil
}

// Expand substitui {nome} pelos parâmetros; marcadores sem parâmetro ficam como estão.
func Expand(tpl string, params map[string]string) string {
	if len(params) == 0 || !strings.Contains(tpl, "{") {
		return tpl
	}
	pairs := make([]string, 0, len(params)*2)
	for k, v := range params {
		pairs = append(pairs, "{"+k+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tpl)
}
