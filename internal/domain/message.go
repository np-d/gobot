package domain

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// ChannelID identifica um canal. A constante de cada canal é exportada pelo
// adaptador correspondente, não pela lib.
type ChannelID string

// Participant identifica o usuário no canal. O ID é opaco.
type Participant struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// InboundMessage é uma mensagem do usuário já normalizada pelo canal.
type InboundMessage struct {
	ID        string // ID no provedor (wamid), usado na deduplicação
	Channel   ChannelID
	AccountID string // nossa conta/número
	From      Participant
	Timestamp time.Time
	Content   Content
	ReplyToID string
}

// ConversationKey devolve a chave da conversa: canal:conta:participante.
func (m InboundMessage) ConversationKey() string {
	return string(m.Channel) + ":" + m.AccountID + ":" + m.From.ID
}

// PlainText devolve o texto da mensagem: o corpo do texto, a legenda da mídia
// ou o título do botão/lista. Vazio para os demais conteúdos.
func (m InboundMessage) PlainText() string {
	switch c := m.Content.(type) {
	case Text:
		return c.Body
	case Media:
		return c.Caption
	case ButtonReply:
		return c.Title
	case ListReply:
		return c.Title
	}
	return ""
}

// Payload devolve o payload de um clique de botão ou de lista; vazio nos
// demais conteúdos.
func (m InboundMessage) Payload() string {
	switch c := m.Content.(type) {
	case ButtonReply:
		return c.ID
	case ListReply:
		return c.ID
	}
	return ""
}

type inboundJSON struct {
	ID        string      `json:"id"`
	Channel   ChannelID   `json:"channel"`
	AccountID string      `json:"account_id"`
	From      Participant `json:"from"`
	Timestamp time.Time   `json:"timestamp"`
	Content   typed       `json:"content"`
	ReplyToID string      `json:"reply_to_id,omitempty"`
}

// MarshalJSON serializa a mensagem com o tipo do conteúdo explícito.
func (m InboundMessage) MarshalJSON() ([]byte, error) {
	j := inboundJSON{ID: m.ID, Channel: m.Channel, AccountID: m.AccountID, From: m.From, Timestamp: m.Timestamp, ReplyToID: m.ReplyToID}
	if m.Content != nil {
		t, err := encodeTyped(m.Content.Kind(), m.Content)
		if err != nil {
			return nil, err
		}
		j.Content = t
	}
	return json.Marshal(j)
}

// UnmarshalJSON desserializa a mensagem reconstruindo o tipo do conteúdo.
func (m *InboundMessage) UnmarshalJSON(b []byte) error {
	var j inboundJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	c, err := decodeContent(j.Content)
	if err != nil {
		return err
	}
	*m = InboundMessage{ID: j.ID, Channel: j.Channel, AccountID: j.AccountID, From: j.From, Timestamp: j.Timestamp, Content: c, ReplyToID: j.ReplyToID}
	return nil
}

// OutboundMessage é uma resposta a entregar pelo canal.
type OutboundMessage struct {
	// ID é determinístico: "{id da mensagem de origem}:{índice}". O
	// Deliverer e o ConversationLog o usam para deduplicar.
	ID        string
	Channel   ChannelID
	AccountID string
	To        string
	Body      OutboundContent
	ReplyToID string
}

// OutboundID monta o ID determinístico de uma resposta.
func OutboundID(sourceMsgID string, index int) string {
	return sourceMsgID + ":" + strconv.Itoa(index)
}

// SourceID devolve o ID da mensagem de origem e o índice de um ID de resposta.
func (m OutboundMessage) SourceID() (string, int) {
	i := strings.LastIndexByte(m.ID, ':')
	if i < 0 {
		return m.ID, 0
	}
	n, err := strconv.Atoi(m.ID[i+1:])
	if err != nil {
		return m.ID, 0
	}
	return m.ID[:i], n
}

type outboundJSON struct {
	ID        string    `json:"id"`
	Channel   ChannelID `json:"channel"`
	AccountID string    `json:"account_id"`
	To        string    `json:"to"`
	Body      typed     `json:"body"`
	ReplyToID string    `json:"reply_to_id,omitempty"`
}

// MarshalJSON serializa a resposta com o tipo do conteúdo explícito.
func (m OutboundMessage) MarshalJSON() ([]byte, error) {
	j := outboundJSON{ID: m.ID, Channel: m.Channel, AccountID: m.AccountID, To: m.To, ReplyToID: m.ReplyToID}
	if m.Body != nil {
		t, err := encodeTyped(m.Body.Kind(), m.Body)
		if err != nil {
			return nil, err
		}
		j.Body = t
	}
	return json.Marshal(j)
}

// UnmarshalJSON desserializa a resposta reconstruindo o tipo do conteúdo.
func (m *OutboundMessage) UnmarshalJSON(b []byte) error {
	var j outboundJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return err
	}
	c, err := decodeOutbound(j.Body)
	if err != nil {
		return err
	}
	*m = OutboundMessage{ID: j.ID, Channel: j.Channel, AccountID: j.AccountID, To: j.To, Body: c, ReplyToID: j.ReplyToID}
	return nil
}
