package gobotlib

import (
	"context"
	"slices"
)

// events acumula os eventos de um turno.
type events struct{ list []Event }

func (e *events) add(ev ...Event) { e.list = append(e.list, ev...) }

func (b *Bot) event(s *Session, msgID, name string, fields map[string]string) Event {
	return Event{Name: name, ConversationKey: s.ConversationKey, MessageID: msgID, Fields: fields}
}

func entryText(m OutboundMessage) string {
	if m.Body == nil {
		return ""
	}
	return m.Body.Plain()
}

// recent carrega o histórico recente (antes de gravar a mensagem atual). Falha
// é registrada e reportada por hook, e não impede a resposta ao usuário.
func (b *Bot) recent(ctx context.Context, key string, ev *events, msgID string) []Entry {
	if b.cfg.history == nil || b.cfg.historySize == 0 {
		return nil
	}
	h, err := b.cfg.history.Recent(ctx, key, b.cfg.historySize)
	if err != nil {
		b.cfg.logger.Error("falha ao ler o histórico recente", "conversation", key, "error", err)
		ev.add(Event{Name: EventHistoryFailed, ConversationKey: key, MessageID: msgID, Fields: map[string]string{"op": "recent"}})
		return nil
	}
	return slices.Clone(h)
}

// recordInbound grava as mensagens recebidas no ConversationLog e no HistoryStore.
func (b *Bot) recordInbound(ctx context.Context, key string, ins []InboundMessage, ev *events) {
	for _, m := range ins {
		m := m
		b.append(ctx, key, Entry{ID: m.ID, ConversationKey: key, Direction: DirectionIn, Text: m.PlainText(), At: m.Timestamp, Inbound: &m}, ev)
	}
}

// recordOutbound grava as respostas geradas (a resposta entra no histórico ao
// gerar o Result, A-08).
func (b *Bot) recordOutbound(ctx context.Context, key string, out []OutboundMessage, ev *events) {
	for _, m := range out {
		m := m
		b.append(ctx, key, Entry{ID: m.ID, ConversationKey: key, Direction: DirectionOut, Text: entryText(m), At: b.cfg.clock.Now(), Outbound: &m}, ev)
	}
}

// append grava a entrada nas duas portas. A falha de uma porta é registrada e
// reportada por hook, mas nunca impede a resposta ao usuário nem a outra gravação.
func (b *Bot) append(ctx context.Context, key string, e Entry, ev *events) {
	if b.cfg.history != nil {
		if err := b.cfg.history.Append(ctx, key, e); err != nil {
			b.cfg.logger.Error("falha ao gravar no HistoryStore", "conversation", key, "entry", e.ID, "error", err)
			ev.add(Event{Name: EventHistoryFailed, ConversationKey: key, MessageID: e.ID, Fields: map[string]string{"op": "append"}})
		}
	}
	if b.cfg.convLog != nil {
		if err := b.cfg.convLog.Append(ctx, e); err != nil {
			b.cfg.logger.Error("falha ao gravar no ConversationLog", "conversation", key, "entry", e.ID, "error", err)
			ev.add(Event{Name: EventLogFailed, ConversationKey: key, MessageID: e.ID, Fields: map[string]string{"op": "append"}})
		}
	}
}
