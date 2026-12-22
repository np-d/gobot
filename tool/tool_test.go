package tool_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/np-d/gobotlib/internal/domain"
	"github.com/np-d/gobotlib/llm"
	"github.com/np-d/gobotlib/message"
	"github.com/np-d/gobotlib/tool"
)

type fn struct {
	spec tool.Spec
	pre  error
	run  func(tool.Call) (tool.Result, error)
	runs *[]string
}

func (f fn) Spec() tool.Spec { return f.spec }
func (f fn) Execute(_ context.Context, _ tool.Context, c tool.Call) (tool.Result, error) {
	if f.runs != nil {
		*f.runs = append(*f.runs, c.Name+"|"+c.IdempotencyKey)
	}
	return f.run(c)
}
func (f fn) Precondition(tool.Context, tool.Call) error { return f.pre }

func ok(string) func(tool.Call) (tool.Result, error) {
	return func(tool.Call) (tool.Result, error) { return tool.Result{Content: "ok"}, nil }
}

func TestRegistry(t *testing.T) {
	a := fn{spec: tool.Spec{Name: "a"}, run: ok("")}
	if _, err := tool.NewRegistry(a, a); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("duplicada: %v", err)
	}
	if _, err := tool.NewRegistry(nil); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("nula: %v", err)
	}
	if _, err := tool.NewRegistry(fn{}); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatalf("sem nome: %v", err)
	}
	r, _ := tool.NewRegistry(a, fn{spec: tool.Spec{Name: "b", States: []domain.State{domain.StateConfirming}}, run: ok("")})
	if got := r.Names(); len(got) != 2 || got[0] != "a" {
		t.Fatalf("names = %v", got)
	}
	if _, ok := r.Get("zzz"); ok {
		t.Fatal("Get")
	}
	if specs := r.Allowed(nil, domain.StateCollecting); len(specs) != 1 || string(specs[0].Schema) != `{"type":"object"}` {
		t.Fatalf("specs = %+v", specs)
	}
	if specs := r.Allowed([]string{"b"}, domain.StateConfirming); len(specs) != 1 || specs[0].Name != "b" {
		t.Fatalf("allowlist + estado = %+v", specs)
	}
}

func TestExecutorSerialAllowlistAndValidation(t *testing.T) {
	var runs []string
	schema := json.RawMessage(`{"type":"object","required":["n"],"properties":{"n":{"type":"integer","minimum":1,"maximum":5}},"additionalProperties":false}`)
	reg, _ := tool.NewRegistry(
		fn{spec: tool.Spec{Name: "count", Schema: schema}, run: ok(""), runs: &runs},
		fn{spec: tool.Spec{Name: "guarded"}, pre: errors.New("não agora"), run: ok(""), runs: &runs},
		fn{spec: tool.Spec{Name: "boom"}, run: func(tool.Call) (tool.Result, error) { return tool.Result{}, errors.New("falhou") }, runs: &runs},
		fn{spec: tool.Spec{Name: "big"}, run: func(tool.Call) (tool.Result, error) {
			return tool.Result{Content: strings.Repeat("x", 5000)}, nil
		}},
		fn{spec: tool.Spec{Name: "end", Terminal: true}, run: func(tool.Call) (tool.Result, error) {
			return tool.Result{Content: "fim", Replies: []message.Message{message.Free("tchau")}}, nil
		}, runs: &runs},
		fn{spec: tool.Spec{Name: "later"}, run: ok(""), runs: &runs},
	)
	ex := tool.NewExecutor(reg)
	tc := tool.Context{Session: &domain.Session{State: domain.StateCollecting}, Message: domain.InboundMessage{ID: "m1"}}
	calls := []llm.ToolCall{
		{ID: "1", Name: "count", Args: json.RawMessage(`{"n":3}`)},
		{ID: "2", Name: "count", Args: json.RawMessage(`{"n":9}`)},
		{ID: "3", Name: "count", Args: json.RawMessage(`{"n":2,"x":1}`)},
		{ID: "4", Name: "guarded", Args: json.RawMessage(`{}`)},
		{ID: "5", Name: "boom"},
		{ID: "6", Name: "nope"},
		{ID: "7", Name: "big"},
		{ID: "8", Name: "end"},
		{ID: "9", Name: "later"},
	}
	out := ex.Execute(context.Background(), tc, calls, nil)
	if len(out.Results) != 9 || !out.Terminal || len(out.Replies) != 1 {
		t.Fatalf("out = %+v", out)
	}
	wantErr := []bool{false, true, true, true, true, true, false, false, true}
	for i, r := range out.Results {
		if r.IsError != wantErr[i] {
			t.Errorf("resultado %d (%s): IsError = %v (%s)", i, r.Call.Name, r.IsError, r.Content)
		}
	}
	if len(out.Results[6].Content) > tool.DefaultMaxResultLen+4 {
		t.Fatal("resultado não foi limitado")
	}
	// Em série, na ordem pedida; chamadas após a terminal não executam; chave de idempotência = msg#índice.
	if got := strings.Join(runs, ","); got != "count|m1#0,boom|m1#4,end|m1#7" {
		t.Fatalf("execuções = %s", got)
	}

	out = ex.Execute(context.Background(), tc, []llm.ToolCall{{ID: "1", Name: "count", Args: json.RawMessage(`{"n":1}`)}}, []string{"later"})
	if !out.Results[0].IsError {
		t.Fatal("fora da allowlist deveria falhar")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out := ex.Execute(ctx, tc, []llm.ToolCall{{Name: "later"}}, nil); !out.Results[0].IsError {
		t.Fatal("contexto cancelado")
	}
}

func TestValidateArgs(t *testing.T) {
	obj := json.RawMessage(`{"type":"object","properties":{
		"s":{"type":"string","minLength":2,"enum":["ab","cd"]},
		"b":{"type":"boolean"},
		"l":{"type":"array","items":{"type":"number"}},
		"o":{"type":"object","properties":{"x":{"type":"string"}},"required":["x"]}}}`)
	tests := []struct {
		name   string
		schema json.RawMessage
		args   string
		ok     bool
	}{
		{"vazio sem schema", nil, ``, true},
		{"não objeto sem schema", nil, `[1]`, false},
		{"json inválido", nil, `{`, false},
		{"ok", obj, `{"s":"ab","b":true,"l":[1,2],"o":{"x":"y"}}`, true},
		{"enum", obj, `{"s":"zz"}`, false},
		{"tipo string", obj, `{"s":1}`, false},
		{"tipo boolean", obj, `{"b":"x"}`, false},
		{"tipo array", obj, `{"l":1}`, false},
		{"item de array", obj, `{"l":["a"]}`, false},
		{"objeto aninhado", obj, `{"o":{}}`, false},
		{"objeto aninhado tipo", obj, `{"o":1}`, false},
		{"minLength", json.RawMessage(`{"type":"object","properties":{"s":{"type":"string","minLength":3}}}`), `{"s":"ab"}`, false},
		{"número", json.RawMessage(`{"type":"object","properties":{"n":{"type":"number"}}}`), `{"n":"1"}`, false},
		{"schema inválido", json.RawMessage(`{`), `{}`, false},
		{"tipo não suportado", json.RawMessage(`{"type":"foo"}`), `{}`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tool.ValidateArgs(tc.schema, json.RawMessage(tc.args))
			if (err == nil) != tc.ok {
				t.Fatalf("err = %v", err)
			}
		})
	}
}
