package openrouter_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/adapters/openrouter"
	"github.com/np-d/gobotlib/decision"
	"github.com/np-d/gobotlib/gobotlibtest"
	"github.com/np-d/gobotlib/llm"
)

const secretKey = "sk-or-SEGREDO"

type fake struct {
	mu    sync.Mutex
	bodys []map[string]any
	auth  string
	path  string
}

func (f *fake) last(t *testing.T) map[string]any {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodys) == 0 {
		t.Fatal("nenhuma requisição")
	}
	return f.bodys[len(f.bodys)-1]
}

func (f *fake) calls() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.bodys) }

func completion(content string, toolCalls string, extra string) string {
	msg := `{"role":"assistant","content":` + content
	if toolCalls != "" {
		msg += `,"tool_calls":` + toolCalls
	}
	msg += `}`
	return `{"id":"gen-1","object":"chat.completion","created":1,"model":"vendor/model-x","system_fingerprint":null,` +
		`"choices":[{"index":0,"finish_reason":"stop","message":` + msg + `}],` +
		`"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"cost":0.0042}` + extra + `}`
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

// server devolve o httptest que simula o OpenRouter; reply recebe o corpo do pedido.
func server(t *testing.T, reply func(n int, body map[string]any) (int, string)) (*httptest.Server, *fake) {
	t.Helper()
	f := &fake{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		f.mu.Lock()
		f.bodys = append(f.bodys, body)
		f.auth, f.path = r.Header.Get("Authorization"), r.URL.Path
		n := len(f.bodys)
		f.mu.Unlock()
		status, out := reply(n, body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, out)
	}))
	t.Cleanup(srv.Close)
	return srv, f
}

func newClient(t *testing.T, url string, opts ...openrouter.Option) *openrouter.Client {
	t.Helper()
	opts = append([]openrouter.Option{openrouter.WithAPIKey(secretKey), openrouter.WithBaseURL(url),
		openrouter.WithChatModel("vendor/chat"), openrouter.WithDecisionModel("vendor/decide")}, opts...)
	c, err := openrouter.New(opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func fixed(status int, body string) func(int, map[string]any) (int, string) {
	return func(int, map[string]any) (int, string) { return status, body }
}

// answerFor monta uma resposta válida a partir do esquema enviado.
func answerFor(body map[string]any) string {
	rf := body["response_format"].(map[string]any)["json_schema"].(map[string]any)["schema"].(map[string]any)
	out := map[string]any{}
	for k, v := range rf["properties"].(map[string]any) {
		props := v.(map[string]any)["properties"].(map[string]any)
		switch {
		case props["p"] != nil:
			out[k] = map[string]any{"p": 0.9}
		case props["probabilities"] != nil:
			ps := map[string]any{}
			for pk := range props["probabilities"].(map[string]any)["properties"].(map[string]any) {
				ps[pk] = 0.5
			}
			out[k] = map[string]any{"probabilities": ps}
		default:
			out[k] = map[string]any{"value": nil, "p_null": 1, "span": nil}
		}
	}
	b, _ := json.Marshal(out)
	return completion(quote(string(b)), "", "")
}

func TestDecisionModelContract(t *testing.T) {
	srv, _ := server(t, func(_ int, body map[string]any) (int, string) { return 200, answerFor(body) })
	gobotlibtest.RunDecisionModelContract(t, func() decision.DecisionModel { return newClient(t, srv.URL) })
}

func req() decision.Request {
	return decision.Request{
		RefDate: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC),
		State: decision.State{
			Message: "pode ser dia 5 de janeiro às 14h",
			Form:    &decision.FormState{Name: "consulta", Filled: map[string]string{"nome": "Maria"}, Missing: []string{"data"}, Current: "data"},
			History: []decision.HistoryLine{{Role: "bot", Text: "Qual a data?"}},
		},
		Questions: map[string]decision.Question{
			"rota_secreta": {Kind: decision.KindChoice, Instructions: "qual rota?", Options: []decision.Option{{ID: "responder", Description: "responde"}, {ID: "corrigir", Description: "corrige"}, {ID: "x", Description: ""}}},
			"saudacao":     {Kind: decision.KindNoul, Instructions: "é saudação?"},
			"raiva":        {Kind: decision.KindScore, Instructions: "frustração?", Levels: []string{"nenhuma", "leve", "alta"}},
			"extrai_data":  {Kind: decision.KindExtract, Instructions: "a data", Extract: &decision.ExtractSpec{Kind: decision.ExtractDate}},
		},
	}
}

func decideWith(t *testing.T, content string) decision.Response {
	t.Helper()
	srv, _ := server(t, fixed(200, completion(quote(content), "", "")))
	resp, err := newClient(t, srv.URL).Decide(context.Background(), req())
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestDecideTranslatesAnswers(t *testing.T) {
	// q1=extrai_data, q2=raiva, q3=rota_secreta, q4=saudacao (ordem alfabética dos IDs).
	resp := decideWith(t, `{
	 "q1":{"value":"2027-01-05","p_null":0.02,"span":"dia 5 de janeiro"},
	 "q2":{"probabilities":{"l1":0.1,"l2":0.2,"l3":0.7}},
	 "q3":{"probabilities":{"o1":0.6,"o2":0.3,"o3":0.3}},
	 "q4":{"p":0.15}}`)
	if resp.RequestID != "gen-1" || resp.Model != "vendor/model-x" || resp.Cost != 0.0042 || len(resp.Answers) != 4 {
		t.Fatalf("resp = %+v", resp)
	}
	d := resp.Answers["extrai_data"]
	if d.Refused || d.Kind != decision.KindExtract || *d.Value != "2027-01-05" || *d.PNull != 0.02 {
		t.Fatalf("extract = %+v", d)
	}
	if d.Span == nil || d.Span.Text != "dia 5 de janeiro" || req().State.Message[d.Span.Start:d.Span.End] != "dia 5 de janeiro" {
		t.Fatalf("span = %+v", d.Span)
	}
	n := resp.Answers["saudacao"]
	if n.Refused || n.P != 0.15 || n.Kind != decision.KindNoul || n.Confidence != nil {
		t.Fatalf("noul = %+v", n)
	}
	ch := resp.Answers["rota_secreta"]
	sum := 0.0
	for _, p := range ch.Probabilities {
		sum += p
	}
	if ch.Choice != "responder" || sum < 0.999 || sum > 1.001 || ch.Probabilities["responder"] < ch.Probabilities["corrigir"] || ch.Confidence == nil || *ch.Confidence != ch.Probabilities["responder"] {
		t.Fatalf("choice = %+v", ch)
	}
	sc := resp.Answers["raiva"]
	if want := 0.2 + 2*0.7; sc.Score < want-1e-9 || sc.Score > want+1e-9 || sc.Probabilities["alta"] != 0.7 {
		t.Fatalf("score = %+v", sc)
	}
}

func TestDecideFailsClosed(t *testing.T) {
	good := `"q1":{"value":null,"p_null":1,"span":null},"q2":{"probabilities":{"l1":0.1,"l2":0.2,"l3":0.7}},"q3":{"probabilities":{"o1":0.6,"o2":0.3,"o3":0.1}},"q4":{"p":0.5}`
	refusedOnly := func(content string, want map[string]bool) {
		t.Helper()
		resp := decideWith(t, content)
		for id, a := range resp.Answers {
			if a.Refused != want[id] {
				t.Errorf("%s: Refused=%v, esperava %v (content=%.60s)", id, a.Refused, want[id], content)
			}
		}
	}
	all := map[string]bool{"extrai_data": true, "raiva": true, "rota_secreta": true, "saudacao": true}
	refusedOnly(`isto não é json`, all)
	refusedOnly(``, all)
	refusedOnly(`{}`, all)
	refusedOnly("```json\n{"+good+"}\n```", map[string]bool{}) // cerca de código é tolerada
	refusedOnly(`{`+strings.Replace(good, `"q4":{"p":0.5}`, `"q4":{"p":1.5}`, 1)+`}`, map[string]bool{"saudacao": true})
	refusedOnly(`{`+strings.Replace(good, `"q4":{"p":0.5}`, `"q4":{"p":-0.1}`, 1)+`}`, map[string]bool{"saudacao": true})
	refusedOnly(`{`+strings.Replace(good, `"q4":{"p":0.5}`, `"q4":{"p":"alto"}`, 1)+`}`, map[string]bool{"saudacao": true})
	refusedOnly(`{`+strings.Replace(good, `"q4":{"p":0.5}`, `"q4":{"probabilities":{"o1":1}}`, 1)+`}`, map[string]bool{"saudacao": true}) // tipo trocado
	refusedOnly(`{`+strings.Replace(good, `"o3":0.1`, `"o9":0.1`, 1)+`}`, map[string]bool{"rota_secreta": true})                          // opção fora da allowlist
	refusedOnly(`{`+strings.Replace(good, `"o3":0.1`, `"o3":2`, 1)+`}`, map[string]bool{"rota_secreta": true})
	refusedOnly(`{`+strings.Replace(good, `"o1":0.6,"o2":0.3,"o3":0.1`, `"o1":0,"o2":0,"o3":0`, 1)+`}`, map[string]bool{"rota_secreta": true})
	refusedOnly(`{`+strings.Replace(good, `"o1":0.6,"o2":0.3,"o3":0.1`, `"o1":0.6,"o2":0.3`, 1)+`}`, map[string]bool{"rota_secreta": true}) // opção faltando
	refusedOnly(`{`+strings.Replace(good, `"p_null":1`, `"p_null":3`, 1)+`}`, map[string]bool{"extrai_data": true})
	refusedOnly(`{`+strings.Replace(good, `"p_null":1,`, ``, 1)+`}`, map[string]bool{"extrai_data": true})
	refusedOnly(`{`+strings.Replace(good, `"q1":{"value":null,"p_null":1,"span":null},`, ``, 1)+`}`, map[string]bool{"extrai_data": true}) // chave ausente
	// valor vazio vira "sem valor", não erro
	resp := decideWith(t, `{`+strings.Replace(good, `"value":null`, `"value":"  "`, 1)+`}`)
	if a := resp.Answers["extrai_data"]; a.Refused || a.Value != nil {
		t.Fatalf("valor vazio: %+v", a)
	}
	// span que não está no texto fica sem posição, para a ancoragem decidir.
	resp = decideWith(t, `{`+strings.Replace(good, `"value":null,"p_null":1,"span":null`, `"value":"2027-01-05","p_null":0.1,"span":"inventado"`, 1)+`}`)
	if a := resp.Answers["extrai_data"]; a.Span == nil || a.Span.Start != 0 || a.Span.End != 0 || a.Span.Text != "inventado" {
		t.Fatalf("span: %+v", a.Span)
	}
}

func TestDecideRequestShape(t *testing.T) {
	srv, f := server(t, func(_ int, body map[string]any) (int, string) { return 200, answerFor(body) })
	c := newClient(t, srv.URL, openrouter.WithMaxTokens(300))
	r := req()
	r.Model = "vendor/custom"
	r.TraceID = "wamid.TRACE-ABC"
	if _, err := c.Decide(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	b := f.last(t)
	raw, _ := json.Marshal(b)
	s := string(raw)
	if b["model"] != "vendor/custom" || b["temperature"] != float64(0) || b["max_completion_tokens"] != float64(300) {
		t.Fatalf("body = %v", b)
	}
	for _, leak := range []string{"rota_secreta", "extrai_data", "saudacao", "raiva", "wamid.TRACE-ABC", secretKey} {
		if strings.Contains(s, leak) {
			t.Errorf("o pedido não deveria conter %q", leak)
		}
	}
	for _, want := range []string{"pode ser dia 5 de janeiro", "qual rota?", "Qual a data?", "2026-12-21", "Maria"} {
		if !strings.Contains(s, want) {
			t.Errorf("o pedido deveria conter %q", want)
		}
	}
	js := b["response_format"].(map[string]any)
	sch := js["json_schema"].(map[string]any)
	if js["type"] != "json_schema" || sch["strict"] != true || sch["name"] != "decisions" {
		t.Fatalf("response_format = %v", js)
	}
	if f.auth != "Bearer "+secretKey || f.path != "/chat/completions" {
		t.Fatalf("auth=%q path=%q", f.auth, f.path)
	}
	// Sem Request.Model usa o modelo de decisão padrão.
	if _, err := c.Decide(context.Background(), req()); err != nil || f.last(t)["model"] != "vendor/decide" {
		t.Fatalf("err=%v", err)
	}
}

func TestDecideValidation(t *testing.T) {
	srv, f := server(t, fixed(200, "{}"))
	noModel, _ := openrouter.New(openrouter.WithAPIKey("k"), openrouter.WithBaseURL(srv.URL))
	if _, err := noModel.Decide(context.Background(), req()); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Fatalf("sem modelo: %v", err)
	}
	c := newClient(t, srv.URL)
	if resp, err := c.Decide(context.Background(), decision.Request{}); err != nil || len(resp.Answers) != 0 {
		t.Fatalf("sem perguntas: %+v %v", resp, err)
	}
	for name, q := range map[string]decision.Question{
		"choice curto": {Kind: decision.KindChoice, Options: []decision.Option{{ID: "a"}}},
		"score curto":  {Kind: decision.KindScore, Levels: []string{"a"}},
		"tipo":         {Kind: decision.Kind(99)},
	} {
		if _, err := c.Decide(context.Background(), decision.Request{Questions: map[string]decision.Question{"q": q}}); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if f.calls() != 0 {
		t.Fatal("pedido inválido não deve ir à rede")
	}
	// Extract sem spec e de cada tipo monta esquema sem falhar.
	for _, k := range []decision.ExtractKind{decision.ExtractText, decision.ExtractNumber, decision.ExtractTime, decision.ExtractDateTime, decision.ExtractDuration, decision.ExtractKind(77)} {
		srv2, _ := server(t, func(_ int, body map[string]any) (int, string) { return 200, answerFor(body) })
		_, err := newClient(t, srv2.URL).Decide(context.Background(), decision.Request{Questions: map[string]decision.Question{"e": {Kind: decision.KindExtract, Extract: &decision.ExtractSpec{Kind: k}}}})
		if err != nil {
			t.Errorf("extract %v: %v", k, err)
		}
	}
	srv3, _ := server(t, func(_ int, body map[string]any) (int, string) { return 200, answerFor(body) })
	if _, err := newClient(t, srv3.URL).Decide(context.Background(), decision.Request{Questions: map[string]decision.Question{"e": {Kind: decision.KindExtract}}}); err != nil {
		t.Fatal(err)
	}
}

func TestDecideEmptyChoicesAndRefusal(t *testing.T) {
	srv, _ := server(t, fixed(200, `{"id":"g","object":"chat.completion","created":1,"model":"m","system_fingerprint":null,"choices":[]}`))
	_, err := newClient(t, srv.URL).Decide(context.Background(), req())
	if err == nil || !gobotlib.IsRetryable(err) {
		t.Fatalf("sem escolhas deve ser retryable: %v", err)
	}
	srv2, _ := server(t, fixed(200, `{"id":"g","object":"chat.completion","created":1,"model":"","system_fingerprint":null,"choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":null,"refusal":"não posso"}}]}`))
	resp, err := newClient(t, srv2.URL).Decide(context.Background(), req())
	if err != nil || resp.Model != "vendor/decide" {
		t.Fatalf("err=%v model=%q", err, resp.Model)
	}
	for id, a := range resp.Answers {
		if !a.Refused {
			t.Errorf("%s deveria ser recusada", id)
		}
	}
}

// ---- chat ----

func toolReq() llm.ModelRequest {
	return llm.ModelRequest{
		System: "Você é um assistente.",
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: "quero agendar"},
			{Role: llm.RoleAssistant, Content: "claro", ToolCalls: []llm.ToolCall{{ID: "c1", Name: "get_slots", Args: json.RawMessage(`{"dia":"seg"}`)}, {ID: "c2", Name: "noop"}}},
			{Role: llm.RoleTool, ToolCallID: "c1", Content: `{"slots":[1]}`},
			{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c3", Name: "reply", Args: json.RawMessage(`{}`)}}},
		},
		Tools: []llm.ToolSpec{
			{Name: "get_slots", Description: "lista horários", Schema: json.RawMessage(`{"type":"object","properties":{"dia":{"type":"string"}}}`)},
			{Name: "reply"},
		},
	}
}

func TestNextTranslatesRequestAndResponse(t *testing.T) {
	calls := `[{"id":"call_1","type":"function","function":{"name":"get_slots","arguments":"{\"dia\":\"ter\"}"}},{"id":"call_2","type":"function","function":{"name":"reply","arguments":""}}]`
	srv, f := server(t, fixed(200, completion(quote("vou ver"), calls, "")))
	c := newClient(t, srv.URL, openrouter.WithChatTemperature(0.3), openrouter.WithMaxTokens(500))
	rq := toolReq()
	rq.ToolChoice = "reply"
	turn, err := c.Next(context.Background(), rq)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Text != "vou ver" || len(turn.ToolCalls) != 2 || turn.ToolCalls[0].ID != "call_1" || turn.ToolCalls[0].Name != "get_slots" || string(turn.ToolCalls[0].Args) != `{"dia":"ter"}` || string(turn.ToolCalls[1].Args) != `{}` {
		t.Fatalf("turn = %+v", turn)
	}
	b := f.last(t)
	if b["model"] != "vendor/chat" || b["temperature"] != 0.3 || b["max_completion_tokens"] != float64(500) {
		t.Fatalf("body = %v", b)
	}
	msgs := b["messages"].([]any)
	roles := []string{}
	for _, m := range msgs {
		roles = append(roles, m.(map[string]any)["role"].(string))
	}
	if strings.Join(roles, ",") != "system,user,assistant,tool,assistant" {
		t.Fatalf("roles = %v", roles)
	}
	as := msgs[2].(map[string]any)
	tcs := as["tool_calls"].([]any)
	if len(tcs) != 2 || tcs[0].(map[string]any)["function"].(map[string]any)["arguments"] != `{"dia":"seg"}` || tcs[1].(map[string]any)["function"].(map[string]any)["arguments"] != "{}" {
		t.Fatalf("tool_calls = %v", tcs)
	}
	if msgs[3].(map[string]any)["tool_call_id"] != "c1" {
		t.Fatalf("tool msg = %v", msgs[3])
	}
	tools := b["tools"].([]any)
	fn := tools[0].(map[string]any)["function"].(map[string]any)
	if len(tools) != 2 || fn["name"] != "get_slots" || fn["description"] != "lista horários" || fn["parameters"].(map[string]any)["type"] != "object" {
		t.Fatalf("tools = %v", tools)
	}
	if empty := tools[1].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any); empty["type"] != "object" {
		t.Fatalf("schema vazio deve virar objeto vazio: %v", empty)
	}
	tc := b["tool_choice"].(map[string]any)
	if tc["type"] != "function" || tc["function"].(map[string]any)["name"] != "reply" {
		t.Fatalf("tool_choice = %v", tc)
	}
	rq.ToolChoice = "required"
	if _, err := c.Next(context.Background(), rq); err != nil || f.last(t)["tool_choice"] != "required" {
		t.Fatalf("err=%v tool_choice=%v", err, f.last(t)["tool_choice"])
	}
	rq.ToolChoice = ""
	if _, err := c.Next(context.Background(), rq); err != nil || f.last(t)["tool_choice"] != nil {
		t.Fatalf("sem ToolChoice não deve enviar o campo: %v", f.last(t)["tool_choice"])
	}
}

func TestNextTextOnlyAndParts(t *testing.T) {
	srv, f := server(t, fixed(200, completion(`[{"type":"text","text":"olá "},{"type":"text","text":"mundo"}]`, "", "")))
	turn, err := newClient(t, srv.URL).Next(context.Background(), llm.ModelRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: "oi"}}})
	if err != nil || turn.Text != "olá mundo" || len(turn.ToolCalls) != 0 {
		t.Fatalf("turn=%+v err=%v", turn, err)
	}
	if b := f.last(t); b["tools"] != nil || b["temperature"] != nil {
		t.Fatalf("sem ferramentas não envia tools: %v", b)
	}
}

func TestNextInvalidInputsAndOutputs(t *testing.T) {
	srv, f := server(t, fixed(200, completion(`null`, `[{"id":"x","type":"function","function":{"name":"","arguments":"{}"}}]`, "")))
	c := newClient(t, srv.URL)
	ctx := context.Background()
	user := []llm.Message{{Role: llm.RoleUser, Content: "oi"}}
	for name, rq := range map[string]llm.ModelRequest{
		"sem mensagens":       {},
		"papel desconhecido":  {Messages: []llm.Message{{Role: "x"}}},
		"tool sem id":         {Messages: []llm.Message{{Role: llm.RoleTool, Content: "r"}}},
		"escolha sem tools":   {Messages: user, ToolChoice: "required"},
		"escolha inexistente": {Messages: user, Tools: []llm.ToolSpec{{Name: "a"}}, ToolChoice: "b"},
		"schema inválido":     {Messages: user, Tools: []llm.ToolSpec{{Name: "a", Schema: json.RawMessage(`{`)}}},
		"schema nulo":         {Messages: user, Tools: []llm.ToolSpec{{Name: "a", Schema: json.RawMessage(`null`)}}},
		"tool sem nome":       {Messages: user, Tools: []llm.ToolSpec{{}}},
	} {
		if _, err := c.Next(ctx, rq); err == nil {
			t.Errorf("%s: deveria falhar", name)
		}
	}
	if f.calls() != 0 {
		t.Fatal("entrada inválida não deve ir à rede")
	}
	if _, err := c.Next(ctx, llm.ModelRequest{Messages: user}); err == nil || gobotlib.IsRetryable(err) {
		t.Fatalf("tool call sem nome: %v", err)
	}
	srv2, _ := server(t, fixed(200, completion(`null`, `[{"id":"x","type":"function","function":{"name":"a","arguments":"[1, SENHA-123"}}]`, "")))
	_, err := newClient(t, srv2.URL).Next(ctx, llm.ModelRequest{Messages: user})
	if err == nil || strings.Contains(err.Error(), "SENHA-123") {
		t.Fatalf("argumentos inválidos devem falhar sem citá-los: %v", err)
	}
	noModel, _ := openrouter.New(openrouter.WithAPIKey("k"), openrouter.WithBaseURL(srv.URL))
	if _, err := noModel.Next(ctx, llm.ModelRequest{Messages: user}); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Fatalf("sem modelo: %v", err)
	}
	srv3, _ := server(t, fixed(200, `{"id":"g","object":"chat.completion","created":1,"model":"m","system_fingerprint":null,"choices":[]}`))
	if _, err := newClient(t, srv3.URL).Next(ctx, llm.ModelRequest{Messages: user}); !gobotlib.IsRetryable(err) {
		t.Fatalf("sem escolhas: %v", err)
	}
}

// ---- erros ----

func TestErrors(t *testing.T) {
	leak := "texto-do-usuario-123"
	cases := []struct {
		name      string
		status    int
		retryable bool
	}{
		{"400", 400, false}, {"401", 401, false}, {"402", 402, false}, {"403", 403, false}, {"404", 404, false},
		{"408", 408, true}, {"413", 413, false}, {"422", 422, false}, {"429", 429, true},
		{"500", 500, true}, {"502", 502, true}, {"503", 503, true}, {"504", 504, true}, {"524", 524, true}, {"529", 529, true},
		{"418 genérico", 418, false}, {"599 genérico", 599, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body := `{"error":{"code":` + "1" + `,"message":"` + leak + `"}}`
			srv, f := server(t, fixed(c.status, body))
			cl := newClient(t, srv.URL)
			for op, call := range map[string]func() error{
				"chat": func() error {
					_, e := cl.Next(context.Background(), llm.ModelRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: leak}}})
					return e
				},
				"decisão": func() error { _, e := cl.Decide(context.Background(), req()); return e },
			} {
				err := call()
				if err == nil {
					t.Fatalf("%s: esperava erro", op)
				}
				var ae *openrouter.APIError
				if !errors.As(err, &ae) || ae.Status != c.status {
					t.Fatalf("%s: err = %v", op, err)
				}
				if gobotlib.IsRetryable(err) != c.retryable {
					t.Fatalf("%s: retryable = %v", op, gobotlib.IsRetryable(err))
				}
				if s := err.Error(); strings.Contains(s, leak) || strings.Contains(s, secretKey) {
					t.Fatalf("%s: o erro vazou dado sensível: %q", op, s)
				}
			}
			if f.calls() != 2 {
				t.Fatalf("o SDK não deveria repetir sozinho: %d chamadas", f.calls())
			}
		})
	}
}

func TestNetworkTimeoutAndContext(t *testing.T) {
	srv, _ := server(t, fixed(200, "{}"))
	c := newClient(t, srv.URL)
	srv.Close()
	_, err := c.Next(context.Background(), llm.ModelRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: "oi"}}})
	if err == nil || !gobotlib.IsRetryable(err) || strings.Contains(err.Error(), "http://") {
		t.Fatalf("queda de rede: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Decide(ctx, req()); err == nil || gobotlib.IsRetryable(err) || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelamento: %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer slow.Close()
	sc := newClient(t, slow.URL, openrouter.WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))
	if _, err := sc.Decide(context.Background(), req()); !gobotlib.IsRetryable(err) {
		t.Fatalf("timeout deve ser retryable: %v", err)
	}
	// Resposta 200 ilegível: erro opaco, não retryable, sem o corpo.
	bad, _ := server(t, fixed(200, `corpo-estranho-SEGREDO`))
	_, err = newClient(t, bad.URL).Next(context.Background(), llm.ModelRequest{Messages: []llm.Message{{Role: llm.RoleUser, Content: "oi"}}})
	if err == nil || strings.Contains(err.Error(), "SEGREDO") {
		t.Fatalf("resposta ilegível: %v", err)
	}
}

func TestNewValidation(t *testing.T) {
	good := []openrouter.Option{openrouter.WithAPIKey("k")}
	bad := map[string][]openrouter.Option{
		"sem chave":        {},
		"cliente nulo":     append([]openrouter.Option{openrouter.WithHTTPClient(nil)}, good...),
		"tokens negativos": append([]openrouter.Option{openrouter.WithMaxTokens(-1)}, good...),
		"temperatura":      append([]openrouter.Option{openrouter.WithDecisionTemperature(3)}, good...),
		"temperatura chat": append([]openrouter.Option{openrouter.WithChatTemperature(-1)}, good...),
		"url":              append([]openrouter.Option{openrouter.WithBaseURL("::")}, good...),
		"url sem host":     append([]openrouter.Option{openrouter.WithBaseURL("ftp://x")}, good...),
	}
	for name, o := range bad {
		if _, err := openrouter.New(o...); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := openrouter.New(good...); err != nil {
		t.Fatal(err)
	}
	if e := (&openrouter.APIError{Status: 429}); !e.Retryable() || !strings.Contains(e.Error(), "429") {
		t.Fatal("APIError")
	}
}
