package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestInboundJSONRoundTrip(t *testing.T) {
	ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []Content{
		Text{Body: "olá"},
		Media{MediaID: "m1", MIME: "image/png", Caption: "foto"},
		ButtonReply{ID: "p", Title: "Sim"},
		ListReply{ID: "l", Title: "Item"},
		Unsupported{Detail: "sticker"},
		nil,
	}
	for _, c := range tests {
		name := "nil"
		if c != nil {
			name = c.Kind()
		}
		t.Run(name, func(t *testing.T) {
			in := InboundMessage{ID: "w1", Channel: "wa", AccountID: "acc", From: Participant{ID: "u", Name: "U"}, Timestamp: ts, Content: c, ReplyToID: "r"}
			b, err := json.Marshal(in)
			if err != nil {
				t.Fatal(err)
			}
			var out InboundMessage
			if err := json.Unmarshal(b, &out); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(in, out) {
				t.Fatalf("got %+v want %+v", out, in)
			}
		})
	}
}

func TestOutboundJSONRoundTrip(t *testing.T) {
	tests := []OutboundContent{
		OutboundText{Body: "oi"},
		OutboundButtons{Body: "x", Buttons: []Button{{ID: "a", Title: "A"}}},
		OutboundTemplate{Name: "t", Params: []string{"1"}},
		nil,
	}
	for _, c := range tests {
		m := OutboundMessage{ID: "w:0", Channel: "wa", AccountID: "a", To: "u", Body: c, ReplyToID: "r"}
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		var out OutboundMessage
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(m, out) {
			t.Fatalf("got %+v want %+v", out, m)
		}
		if c != nil {
			_ = c.Plain()
		}
	}
}

func TestDecodeErrors(t *testing.T) {
	var in InboundMessage
	if err := json.Unmarshal([]byte(`{"content":{"type":"x"}}`), &in); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("err = %v", err)
	}
	var out OutboundMessage
	if err := json.Unmarshal([]byte(`{"body":{"type":"x"}}`), &out); !errors.Is(err, ErrInvalidMessage) {
		t.Fatalf("err = %v", err)
	}
	if err := json.Unmarshal([]byte(`{`), &in); err == nil {
		t.Fatal("esperava erro")
	}
	if err := json.Unmarshal([]byte(`{`), &out); err == nil {
		t.Fatal("esperava erro")
	}
}

func TestInboundHelpers(t *testing.T) {
	m := InboundMessage{Channel: "wa", AccountID: "a", From: Participant{ID: "u"}}
	if got := m.ConversationKey(); got != "wa:a:u" {
		t.Fatalf("key = %q", got)
	}
	tests := []struct {
		c       Content
		text    string
		payload string
	}{
		{Text{Body: "x"}, "x", ""},
		{Media{Caption: "c"}, "c", ""},
		{ButtonReply{ID: "p", Title: "t"}, "t", "p"},
		{ListReply{ID: "p", Title: "t"}, "t", "p"},
		{Unsupported{}, "", ""},
	}
	for _, tc := range tests {
		m.Content = tc.c
		if m.PlainText() != tc.text || m.Payload() != tc.payload {
			t.Errorf("%T: %q %q", tc.c, m.PlainText(), m.Payload())
		}
	}
}

func TestOutboundID(t *testing.T) {
	id := OutboundID("wamid.1", 2)
	src, i := OutboundMessage{ID: id}.SourceID()
	if src != "wamid.1" || i != 2 {
		t.Fatalf("%q %d", src, i)
	}
	if s, i := (OutboundMessage{ID: "x"}).SourceID(); s != "x" || i != 0 {
		t.Fatal(s, i)
	}
	if s, i := (OutboundMessage{ID: "x:y"}).SourceID(); s != "x:y" || i != 0 {
		t.Fatal(s, i)
	}
}

func TestSession(t *testing.T) {
	s := Session{State: StateCollecting, Draft: json.RawMessage(`{}`), PendingValue: &PendingValue{Field: "a"}}
	if !s.Active() {
		t.Fatal("deveria estar ativa")
	}
	s.MarkFilled("a")
	s.MarkFilled("a")
	s.MarkFilled("b")
	if len(s.FilledFields) != 2 || !s.IsFilled("a") {
		t.Fatalf("filled = %v", s.FilledFields)
	}
	c := s.Clone()
	c.Unfill("a")
	c.PendingValue.Field = "z"
	c.Draft[0] = '['
	if !s.IsFilled("a") || s.PendingValue.Field != "a" || s.Draft[0] != '{' {
		t.Fatal("Clone não é profundo")
	}
	s.State = StateCompleted
	if s.Active() {
		t.Fatal("concluída não é ativa")
	}
}

func TestErrors(t *testing.T) {
	wrapped := fmt.Errorf("x: %w", ErrVersionConflict)
	if !errors.Is(wrapped, ErrVersionConflict) || !IsRetryable(wrapped) {
		t.Fatal("ErrVersionConflict deve ser transitório")
	}
	if IsRetryable(ErrNoFlow) || IsRetryable(nil) {
		t.Fatal("ErrNoFlow não é transitório")
	}
	base := errors.New("rede")
	m := MarkRetryable(base)
	if !IsRetryable(m) || !errors.Is(m, base) || m.Error() != "rede" {
		t.Fatal("MarkRetryable")
	}
	if MarkRetryable(nil) != nil {
		t.Fatal("nil")
	}
	if ErrNoFlow.Error() == "" {
		t.Fatal("mensagem vazia")
	}
}

func TestSystemClock(t *testing.T) {
	if SystemClock.Now(SystemClock{}).IsZero() {
		t.Fatal("zero")
	}
}
