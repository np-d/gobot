package openrouter

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/OpenRouterTeam/go-sdk/models/components"
	"github.com/OpenRouterTeam/go-sdk/optionalnullable"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/telemetry"
)

// Next implementa llm.Model: uma chamada de chat com tool calling. Traduz
// ToolSpec em function calling e a resposta em ModelTurn; as ferramentas nunca
// são executadas aqui.
func (c *Client) Next(ctx context.Context, req llm.ModelRequest) (llm.ModelTurn, error) {
	if c.chatModel == "" {
		return llm.ModelTurn{}, fmt.Errorf("%w: WithChatModel é obrigatório para o agente", gobotlib.ErrInvalidConfig)
	}
	chatReq, err := c.chatRequest(req)
	if err != nil {
		return llm.ModelTurn{}, err
	}
	ctx, span := telemetry.Start(ctx, "openrouter.chat",
		telemetry.Debug(telemetry.String("model", c.chatModel)), telemetry.Int("tools", len(req.Tools)))
	defer span.End()
	res, err := c.sdk.Chat.Send(ctx, chatReq, nil)
	if err != nil {
		err = wrapErr(ctx, "chat", err)
		span.RecordError(err)
		return llm.ModelTurn{}, err
	}
	if res == nil || res.ChatResult == nil || len(res.ChatResult.Choices) == 0 {
		err := gobotlib.MarkRetryable(fmt.Errorf("openrouter: chat: resposta sem escolhas"))
		span.RecordError(err)
		return llm.ModelTurn{}, err
	}
	annotate(span, res.ChatResult)
	turn, err := parseTurn(res.ChatResult.Choices[0].Message)
	if err != nil {
		span.RecordError(err)
	}
	return turn, err
}

func annotate(span telemetry.Span, r *components.ChatResult) {
	if r.Usage != nil {
		span.SetAttributes(telemetry.Int("tokens.prompt", int(r.Usage.PromptTokens)), telemetry.Int("tokens.completion", int(r.Usage.CompletionTokens)))
	}
}

func (c *Client) chatRequest(req llm.ModelRequest) (components.ChatRequest, error) {
	msgs, err := toMessages(req)
	if err != nil {
		return components.ChatRequest{}, err
	}
	cr := components.ChatRequest{Model: &c.chatModel, Messages: msgs}
	if c.chatTemp != nil {
		cr.Temperature = optionalnullable.From(c.chatTemp)
	}
	if c.maxTokens > 0 {
		mt := c.maxTokens
		cr.MaxCompletionTokens = optionalnullable.From(&mt)
	}
	if len(req.Tools) == 0 {
		if req.ToolChoice != "" {
			return cr, fmt.Errorf("%w: ToolChoice %q sem ferramentas", gobotlib.ErrInvalidConfig, req.ToolChoice)
		}
		return cr, nil
	}
	names := map[string]bool{}
	for _, t := range req.Tools {
		ft, err := toTool(t)
		if err != nil {
			return cr, err
		}
		names[t.Name] = true
		cr.Tools = append(cr.Tools, ft)
	}
	switch req.ToolChoice {
	case "":
	case "required":
		tc := components.CreateChatToolChoiceChatToolChoiceRequired(components.ChatToolChoiceRequiredRequired)
		cr.ToolChoice = &tc
	default:
		if !names[req.ToolChoice] {
			return cr, fmt.Errorf("%w: ToolChoice nomeia uma ferramenta que não foi oferecida", gobotlib.ErrInvalidConfig)
		}
		tc := components.CreateChatToolChoiceChatNamedToolChoice(components.ChatNamedToolChoice{
			Type: components.ChatNamedToolChoiceTypeFunction, Function: components.ChatNamedToolChoiceFunction{Name: req.ToolChoice},
		})
		cr.ToolChoice = &tc
	}
	return cr, nil
}

func toTool(t llm.ToolSpec) (components.ChatFunctionTool, error) {
	if t.Name == "" {
		return components.ChatFunctionTool{}, fmt.Errorf("%w: ferramenta sem nome", gobotlib.ErrInvalidConfig)
	}
	schema := map[string]any{"type": "object", "properties": map[string]any{}}
	if len(t.Schema) > 0 {
		schema = nil
		if err := json.Unmarshal(t.Schema, &schema); err != nil || schema == nil {
			return components.ChatFunctionTool{}, fmt.Errorf("%w: JSON Schema inválido na ferramenta %q", gobotlib.ErrInvalidConfig, t.Name)
		}
	}
	fn := components.ChatFunctionToolFunctionFunction{Name: t.Name, Parameters: schema}
	if t.Description != "" {
		d := t.Description
		fn.Description = &d
	}
	return components.CreateChatFunctionToolChatFunctionToolFunction(components.ChatFunctionToolFunction{
		Type: components.ChatFunctionToolTypeFunction, Function: fn,
	}), nil
}

func toMessages(req llm.ModelRequest) ([]components.ChatMessages, error) {
	var out []components.ChatMessages
	if req.System != "" {
		out = append(out, components.CreateChatMessagesSystem(components.ChatSystemMessage{
			Role: components.ChatSystemMessageRoleSystem, Content: components.CreateChatSystemMessageContentStr(req.System),
		}))
	}
	for _, m := range req.Messages {
		switch m.Role {
		case llm.RoleUser:
			out = append(out, components.CreateChatMessagesUser(components.ChatUserMessage{
				Role: components.ChatUserMessageRoleUser, Content: components.CreateChatUserMessageContentStr(m.Content),
			}))
		case llm.RoleAssistant:
			am := components.ChatAssistantMessage{Role: components.ChatAssistantMessageRoleAssistant}
			if m.Content != "" {
				content := components.CreateChatAssistantMessageContentStr(m.Content)
				am.Content = optionalnullable.From(&content)
			}
			for _, tc := range m.ToolCalls {
				args := string(tc.Args)
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				am.ToolCalls = append(am.ToolCalls, components.ChatToolCall{
					ID: tc.ID, Type: components.ChatToolCallTypeFunction,
					Function: components.ChatToolCallFunction{Name: tc.Name, Arguments: args},
				})
			}
			out = append(out, components.CreateChatMessagesAssistant(am))
		case llm.RoleTool:
			if m.ToolCallID == "" {
				return nil, fmt.Errorf("%w: resultado de ferramenta sem ToolCallID", gobotlib.ErrInvalidMessage)
			}
			out = append(out, components.CreateChatMessagesTool(components.ChatToolMessage{
				Role: components.ChatToolMessageRoleTool, ToolCallID: m.ToolCallID, Content: components.CreateChatToolMessageContentStr(m.Content),
			}))
		default:
			return nil, fmt.Errorf("%w: papel de mensagem desconhecido %q", gobotlib.ErrInvalidMessage, m.Role)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: pedido sem mensagens", gobotlib.ErrInvalidMessage)
	}
	return out, nil
}

// parseTurn converte a mensagem do assistente em ModelTurn. Chamada de
// ferramenta sem nome ou com argumentos que não são um objeto JSON é erro não
// retryable (e o erro nunca cita os argumentos).
func parseTurn(m components.ChatAssistantMessage) (llm.ModelTurn, error) {
	var turn llm.ModelTurn
	if c, ok := m.Content.Get(); ok && c != nil {
		turn.Text = contentText(*c)
	}
	for _, tc := range m.ToolCalls {
		if tc.Function.Name == "" {
			return llm.ModelTurn{}, fmt.Errorf("openrouter: chat: chamada de ferramenta sem nome")
		}
		args := strings.TrimSpace(tc.Function.Arguments)
		if args == "" {
			args = "{}"
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal([]byte(args), &obj); err != nil {
			return llm.ModelTurn{}, fmt.Errorf("openrouter: chat: argumentos da ferramenta %q não são um objeto JSON", tc.Function.Name)
		}
		turn.ToolCalls = append(turn.ToolCalls, llm.ToolCall{ID: tc.ID, Name: tc.Function.Name, Args: json.RawMessage(args)})
	}
	return turn, nil
}

func contentText(c components.ChatAssistantMessageContent) string {
	if c.Str != nil {
		return *c.Str
	}
	var sb strings.Builder
	for _, it := range c.ArrayOfChatContentItems {
		if it.ChatContentText != nil {
			sb.WriteString(it.ChatContentText.Text)
		}
	}
	return sb.String()
}
