// Package llm define a porta do LLM de chat com tool calling (seção 13.3).
//
// O domínio roda o loop do agente e o adaptador faz uma chamada por vez
// (Model.Next). O LLM só gera linguagem e propõe chamadas de ferramenta; ele
// nunca grava dados definitivos.
package llm

import (
	"context"
	"encoding/json"
)

// Model é a porta do LLM. Uma chamada por vez.
//
// Contrato: Next respeita o contexto; erros transitórios (429, 5xx)
// implementam Retryable; a execução das ferramentas é sempre do domínio.
type Model interface {
	// Next devolve o próximo turno do modelo para o pedido.
	Next(ctx context.Context, req ModelRequest) (ModelTurn, error)
}

// Role é o papel de uma mensagem do chat.
type Role string

// Papéis das mensagens.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message é uma mensagem do transcript enviado ao modelo.
type Message struct {
	Role    Role
	Content string
	// ToolCalls são as chamadas pedidas pelo modelo (papel assistant).
	ToolCalls []ToolCall
	// ToolCallID liga um resultado (papel tool) à chamada correspondente.
	ToolCallID string
}

// ToolSpec descreve uma ferramenta oferecida ao modelo.
type ToolSpec struct {
	Name        string
	Description string
	// Schema é o JSON Schema dos argumentos.
	Schema json.RawMessage
}

// ToolCall é uma chamada de ferramenta pedida pelo modelo.
type ToolCall struct {
	ID   string
	Name string
	Args json.RawMessage
}

// ModelRequest é o pedido de um turno.
type ModelRequest struct {
	System   string
	Messages []Message
	// Tools são só as ferramentas permitidas no estado atual.
	Tools []ToolSpec
	// ToolChoice força uma ferramenta pelo nome (ex.: "reply") ou, com o valor
	// "required", exige alguma; vazio deixa o modelo escolher.
	ToolChoice string
}

// ModelTurn é a resposta do modelo: texto livre e/ou chamadas de ferramenta.
type ModelTurn struct {
	Text      string
	ToolCalls []ToolCall
}
