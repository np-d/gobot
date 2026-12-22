package domain

import (
	"encoding/json"
	"fmt"
)

// Content é o conteúdo de uma mensagem recebida. A união é selada: só os
// tipos deste pacote a implementam (Text, Media, ButtonReply, ListReply,
// Unsupported).
type Content interface {
	isContent()
	// Kind devolve o nome estável do tipo, usado na serialização.
	Kind() string
}

// Text é uma mensagem de texto.
type Text struct{ Body string }

// Media é uma mídia (imagem, áudio, documento) identificada por ID do canal.
type Media struct {
	MediaID string
	MIME    string
	Caption string
}

// ButtonReply é o clique do usuário em um botão; ID é o payload do botão.
type ButtonReply struct{ ID, Title string }

// ListReply é a escolha do usuário em uma lista; ID é o payload do item.
type ListReply struct{ ID, Title string }

// Unsupported representa um conteúdo que o canal não soube converter.
type Unsupported struct{ Detail string }

func (Text) isContent()        {}
func (Media) isContent()       {}
func (ButtonReply) isContent() {}
func (ListReply) isContent()   {}
func (Unsupported) isContent() {}

// Kind implementa Content.
func (Text) Kind() string { return "text" }

// Kind implementa Content.
func (Media) Kind() string { return "media" }

// Kind implementa Content.
func (ButtonReply) Kind() string { return "button_reply" }

// Kind implementa Content.
func (ListReply) Kind() string { return "list_reply" }

// Kind implementa Content.
func (Unsupported) Kind() string { return "unsupported" }

// OutboundContent é o conteúdo de uma mensagem a enviar. União selada:
// OutboundText, OutboundButtons e OutboundTemplate.
type OutboundContent interface {
	isOutbound()
	// Kind devolve o nome estável do tipo, usado na serialização.
	Kind() string
	// Plain devolve uma versão em texto puro (para histórico e degradação).
	Plain() string
}

// Button é um botão de resposta rápida.
type Button struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// OutboundText é uma mensagem de texto simples.
type OutboundText struct{ Body string }

// OutboundButtons é um texto acompanhado de botões.
type OutboundButtons struct {
	Body    string
	Buttons []Button
}

// OutboundTemplate é um template aprovado pelo canal (uso futuro).
type OutboundTemplate struct {
	Name   string
	Params []string
}

func (OutboundText) isOutbound()     {}
func (OutboundButtons) isOutbound()  {}
func (OutboundTemplate) isOutbound() {}

// Kind implementa OutboundContent.
func (OutboundText) Kind() string { return "text" }

// Kind implementa OutboundContent.
func (OutboundButtons) Kind() string { return "buttons" }

// Kind implementa OutboundContent.
func (OutboundTemplate) Kind() string { return "template" }

// Plain implementa OutboundContent.
func (c OutboundText) Plain() string { return c.Body }

// Plain implementa OutboundContent.
func (c OutboundButtons) Plain() string { return c.Body }

// Plain implementa OutboundContent.
func (c OutboundTemplate) Plain() string { return c.Name }

type typed struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

func encodeTyped(kind string, v any) (typed, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return typed{}, err
	}
	return typed{Type: kind, Data: b}, nil
}

func decodeContent(t typed) (Content, error) {
	switch t.Type {
	case "":
		return nil, nil
	case "text":
		var c Text
		return c, json.Unmarshal(t.Data, &c)
	case "media":
		var c Media
		return c, json.Unmarshal(t.Data, &c)
	case "button_reply":
		var c ButtonReply
		return c, json.Unmarshal(t.Data, &c)
	case "list_reply":
		var c ListReply
		return c, json.Unmarshal(t.Data, &c)
	case "unsupported":
		var c Unsupported
		return c, json.Unmarshal(t.Data, &c)
	}
	return nil, fmt.Errorf("%w: conteúdo %q", ErrInvalidMessage, t.Type)
}

func decodeOutbound(t typed) (OutboundContent, error) {
	switch t.Type {
	case "":
		return nil, nil
	case "text":
		var c OutboundText
		return c, json.Unmarshal(t.Data, &c)
	case "buttons":
		var c OutboundButtons
		return c, json.Unmarshal(t.Data, &c)
	case "template":
		var c OutboundTemplate
		return c, json.Unmarshal(t.Data, &c)
	}
	return nil, fmt.Errorf("%w: conteúdo de saída %q", ErrInvalidMessage, t.Type)
}
