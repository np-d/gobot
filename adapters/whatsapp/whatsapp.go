// Package whatsapp é o adaptador pronto da gobotlib para a WhatsApp Cloud API
// (Meta). Vive em módulo próprio e usa só a biblioteca padrão (net/http): a
// Meta não oferece SDK oficial em Go.
//
// Dois componentes, independentes:
//
//   - Sender implementa gobotlib.Sender: texto, botões de resposta, lista e
//     template.
//   - Webhook é um http.Handler: verifica o webhook (GET), valida a assinatura
//     X-Hub-Signature-256 (POST), converte o payload em gobotlib.InboundMessage
//     e entrega a um gobotlib.Inbox (runtime.Ingress ou uma função que chama
//     Bot.Handle). O pacote não sobe servidor: a aplicação monta o handler.
//
// Uso:
//
//	snd, err := whatsapp.NewSender(
//	    whatsapp.WithAccessToken(token), whatsapp.WithPhoneNumberID(id))
//	hook, err := whatsapp.NewWebhook(ingress,
//	    whatsapp.WithVerifyToken(verify), whatsapp.WithAppSecret(secret))
//	mux.Handle("/webhook/whatsapp", hook)
//
// Privacidade: erros, spans e logs nunca carregam texto do usuário, telefone,
// token nem o corpo de erro devolvido pela Meta; só status HTTP e códigos de
// erro numéricos.
//
// Limitação conhecida (canais sem botões): o WhatsApp sempre suporta botões e
// listas, então o Sender anuncia Buttons e Lists. Só quando o menu não cabe nos
// limites do canal (mais de 10 opções ou títulos longos demais) ele cai para
// texto numerado, e nesse caso nada converte a resposta "1" de volta no payload
// do botão: a aplicação deve manter os menus dentro dos limites.
package whatsapp

import (
	"github.com/np-d/gobotlib"
)

// Channel é o identificador do canal WhatsApp em gobotlib.InboundMessage.
const Channel gobotlib.ChannelID = "whatsapp"

// Limites da Cloud API (em caracteres).
const (
	// MaxTextLen é o limite de uma mensagem de texto.
	MaxTextLen = 4096
	// MaxButtons é o número máximo de botões de resposta.
	MaxButtons = 3
	// MaxListRows é o número máximo de itens de uma lista.
	MaxListRows = 10

	maxButtonBody  = 1024
	maxButtonTitle = 20
	maxButtonID    = 256
	maxRowTitle    = 24
	maxRowID       = 200
	maxListBody    = 4096
	maxListLabel   = 20
)

// DefaultAPIVersion é a versão da Graph API usada quando a aplicação não
// escolhe outra (WithAPIVersion).
const DefaultAPIVersion = "v26.0"
