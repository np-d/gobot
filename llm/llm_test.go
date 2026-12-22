package llm_test

import (
	"context"
	"testing"

	"github.com/np-d/gobotlib/llm"
)

type fixed struct{ text string }

func (f fixed) Next(context.Context, llm.ModelRequest) (llm.ModelTurn, error) {
	return llm.ModelTurn{Text: f.text}, nil
}

func TestModelContractShape(t *testing.T) {
	var m llm.Model = fixed{"oi"}
	turn, err := m.Next(context.Background(), llm.ModelRequest{
		System:   "s",
		Messages: []llm.Message{{Role: llm.RoleUser, Content: "x"}},
		Tools:    []llm.ToolSpec{{Name: "t"}},
	})
	if err != nil || turn.Text != "oi" || len(turn.ToolCalls) != 0 {
		t.Fatalf("turn=%+v err=%v", turn, err)
	}
}
