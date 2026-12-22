// Package main é o exemplo do form de cadastro (seção 11.1 da arquitetura):
// um programa de terminal que conversa com o Bot pelo motor programado. O
// mesmo fluxo roda com o motor híbrido nos testes.
//
// Execute com: go run ./examples/cadastro
//
// Digite o texto normalmente; quando a mensagem do bot trouxer botões, digite o
// número do botão. Uma linha vazia ou EOF encerra o programa.
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/form/validate"
	"github.com/np-d/gobotlib/gobotlibtest"
)

// Cadastro é o form tipado entregue ao SubmissionSink depois da confirmação.
type Cadastro struct {
	Nome   string
	Email  string
	CPF    string
	Cidade string
}

// Definition devolve a definição do form: acessores tipados (sem reflection) e,
// em cada campo, as faixas de decisão e o texto da pergunta.
func Definition() *form.Definition[Cadastro] {
	bands := decision.Bands{Act: 0.9, Reject: 0.6}
	return form.New[Cadastro]("cadastro",
		form.String("nome", func(c *Cadastro) *string { return &c.Nome },
			form.Ask("ask.nome"), form.Describe("nome completo"), form.Label("Nome"), form.Bands(bands), form.Validate(validate.MinLen(3))),
		form.String("email", func(c *Cadastro) *string { return &c.Email },
			form.Ask("ask.email"), form.Describe("e-mail"), form.Label("E-mail"), form.Bands(bands), form.Validate(validate.Email)),
		form.String("cpf", func(c *Cadastro) *string { return &c.CPF },
			form.Ask("ask.cpf"), form.Label("CPF"), form.Programmed(), form.Validate(validate.CPF)), // dado sensível: nunca vai a modelos
		form.String("cidade", func(c *Cadastro) *string { return &c.Cidade },
			form.Ask("ask.cidade"), form.Describe("cidade onde mora"), form.Label("Cidade"), form.Bands(decision.Bands{Act: 0.85, Reject: 0.5}), form.Verify(form.VerifySkipOnAct)),
		form.Confirm("confirm.summary"),
	)
}

// Flow devolve o fluxo do cadastro, com as faixas das perguntas de fluxo
// (usadas só pelos motores guiado e híbrido).
func Flow() (flow.Flow, error) {
	return flow.New("cadastro",
		flow.WithForm(Definition()),
		flow.WithDecisionBands(map[string]decision.Bands{
			decision.QRoute:       {Act: 0.9, Reject: 0.6},
			decision.QHasValue:    {Act: 0.8, Reject: 0.5},
			decision.QFieldToFix:  {Act: 0.8, Reject: 0.5},
			decision.QFrustration: {Act: 0.9, Reject: 0.5},
			decision.QExactValue:  {Act: 0.9, Reject: 0.6},
		}),
	)
}

// Catalog devolve as perguntas do cadastro em pt-BR.
func Catalog(k *gobotlibtest.Kit) {
	k.Catalog.Set("ask.nome", "Qual é o seu nome completo?")
	k.Catalog.Set("ask.email", "Qual é o seu e-mail?")
	k.Catalog.Set("ask.cpf", "Qual é o seu CPF?")
	k.Catalog.Set("ask.cidade", "Em que cidade você mora?")
}

// NewBot monta o Bot do exemplo sobre os fakes em memória do kit. Aplicações
// reais trocam o kit pelos adaptadores (Redis, Postgres, WhatsApp…).
func NewBot(k *gobotlibtest.Kit, eng engine.Engine, extra ...gobotlib.Option) (*gobotlib.Bot, error) {
	fl, err := Flow()
	if err != nil {
		return nil, err
	}
	Catalog(k)
	opts := append(k.Options(), gobotlib.WithFlows(fl))
	if eng != nil {
		opts = append(opts, gobotlib.WithEngine(eng))
	}
	return gobotlib.New(k.Sessions, append(opts, extra...)...)
}

// Run conversa com o usuário por in/out até o EOF ou uma linha vazia.
func Run(ctx context.Context, bot *gobotlib.Bot, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	var buttons []gobotlib.Button
	n := 0
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			return nil
		}
		n++
		msg := gobotlib.InboundMessage{ID: fmt.Sprintf("m%d", n), Channel: "terminal", AccountID: "local", From: gobotlib.Participant{ID: "voce"}}
		if i, err := strconv.Atoi(line); err == nil && i >= 1 && i <= len(buttons) {
			msg.Content = gobotlib.ButtonReply{ID: buttons[i-1].ID, Title: buttons[i-1].Title}
		} else {
			msg.Content = gobotlib.Text{Body: line}
		}
		res, err := bot.Handle(ctx, msg)
		if err != nil {
			return err
		}
		buttons = nil
		for _, m := range res.Messages {
			switch b := m.Body.(type) {
			case gobotlib.OutboundText:
				fmt.Fprintf(out, "bot: %s\n", b.Body)
			case gobotlib.OutboundButtons:
				fmt.Fprintf(out, "bot: %s\n", b.Body)
				for i, btn := range b.Buttons {
					fmt.Fprintf(out, "     [%d] %s\n", i+1, btn.Title)
				}
				buttons = b.Buttons
			}
		}
		if res.Submission != nil {
			c := res.Submission.Form.(Cadastro)
			fmt.Fprintf(out, "[cadastro enviado: %s <%s> — %s]\n", c.Nome, c.Email, c.Cidade)
		}
	}
	return sc.Err()
}

func main() {
	k := gobotlibtest.NewKit()
	bot, err := NewBot(k, nil)
	if err == nil {
		fmt.Println("(linha vazia encerra; digite o número para usar um botão)")
		err = Run(context.Background(), bot, os.Stdin, os.Stdout)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "erro:", err) // a lib não chama os.Exit; o exemplo também não
	}
}
