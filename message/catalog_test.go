package message_test

import (
	"context"
	"errors"
	"testing"

	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/message"
)

type fakeRewriter struct {
	text string
	ok   bool
	n    int
}

func (f *fakeRewriter) Rewrite(context.Context, message.Message, string) (string, bool) {
	f.n++
	return f.text, f.ok
}

func TestCatalogRender(t *testing.T) {
	rw := &fakeRewriter{text: "reescrito", ok: true}
	c := message.NewCatalog(message.WithEntries(map[string]string{"ask.nome": "Qual o seu nome, {nome}?"}), message.WithRewriter(rw))
	ctx := context.Background()
	tests := []struct {
		name      string
		m         message.Message
		want      string
		rewritten bool
	}{
		{"fixed", message.Message{Key: "ask.nome", Params: map[string]string{"nome": "Ana"}}, "Qual o seu nome, Ana?", false},
		{"tailored", message.Message{Key: "ask.nome", Mode: message.Tailored}, "reescrito", true},
		{"locked nunca reescreve", message.Message{Key: "ask.nome", Mode: message.Locked}, "Qual o seu nome, {nome}?", false},
		{"texto livre", message.Free("oi"), "oi", false},
		{"padrão da lib", message.Message{Key: "info.retry"}, "Não entendi. Pode repetir?", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := rw.n
			out, err := c.Render(ctx, tc.m)
			if err != nil {
				t.Fatal(err)
			}
			if out.Plain() != tc.want {
				t.Fatalf("texto = %q, want %q", out.Plain(), tc.want)
			}
			if (rw.n > before) != tc.rewritten {
				t.Fatalf("reescrita chamada = %v", rw.n > before)
			}
		})
	}
}

func TestTailorFailureKeepsFixed(t *testing.T) {
	c := message.NewCatalog(message.WithEntries(map[string]string{"k": "fixo"}), message.WithRewriter(&fakeRewriter{text: "x", ok: false}))
	out, err := c.Render(context.Background(), message.Message{Key: "k", Mode: message.Tailored})
	if err != nil || out.Plain() != "fixo" {
		t.Fatalf("%v %v", out, err)
	}
}

func TestRenderButtonsAndErrors(t *testing.T) {
	c := message.NewCatalog(message.WithoutDefaults())
	c.Set("k", "texto")
	if !c.Has("k") || c.Has("info.retry") {
		t.Fatal("Has / WithoutDefaults")
	}
	out, err := c.Render(context.Background(), message.Message{Key: "k", Buttons: []domain.Button{{ID: "a", Title: "A"}}})
	if err != nil {
		t.Fatal(err)
	}
	if b, ok := out.(domain.OutboundButtons); !ok || len(b.Buttons) != 1 {
		t.Fatalf("out = %#v", out)
	}
	if _, err := c.Render(context.Background(), message.Message{Key: "nada"}); !errors.Is(err, domain.ErrUnknownMessage) {
		t.Fatalf("err = %v", err)
	}
	if c.Text("nada", "padrão") != "padrão" || c.Text("k", "") != "texto" {
		t.Fatal("Text")
	}
	if message.Ask("k", nil).Key != "k" {
		t.Fatal("Ask")
	}
	for _, m := range []message.Mode{message.Fixed, message.Tailored, message.Locked} {
		if m.String() == "" {
			t.Fatal("String")
		}
	}
	if message.Expand("{a} {b}", map[string]string{"a": "1"}) != "1 {b}" {
		t.Fatal("Expand")
	}
}
