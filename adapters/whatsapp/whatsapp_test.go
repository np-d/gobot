package whatsapp_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/adapters/whatsapp"
	"github.com/np-d/gobotlib/gobotlibtest"
)

const (
	testToken  = "TOKEN-SECRETO-123"
	testPhone  = "5511999990000"
	testSecret = "app-secret"
)

type recorder struct {
	mu     sync.Mutex
	bodies []map[string]any
	auth   string
	path   string
}

func (r *recorder) last(t *testing.T) map[string]any {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.bodies) == 0 {
		t.Fatal("nenhuma requisição")
	}
	return r.bodies[len(r.bodies)-1]
}

func (r *recorder) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.bodies) }

// graph simula a Graph API; reply decide a resposta (nil = 200).
func graph(t *testing.T, reply func(n int) (int, string)) (*httptest.Server, *recorder) {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		rec.mu.Lock()
		rec.bodies = append(rec.bodies, m)
		rec.auth, rec.path = r.Header.Get("Authorization"), r.URL.Path
		n := len(rec.bodies)
		rec.mu.Unlock()
		status, body := 200, `{"messages":[{"id":"wamid.OUT"}]}`
		if reply != nil {
			status, body = reply(n)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv, rec
}

func newSender(t *testing.T, url string, opts ...whatsapp.SenderOption) *whatsapp.Sender {
	t.Helper()
	opts = append([]whatsapp.SenderOption{whatsapp.WithAccessToken(testToken), whatsapp.WithPhoneNumberID("PN1"), whatsapp.WithBaseURL(url)}, opts...)
	s, err := whatsapp.NewSender(opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func msg(body gobotlib.OutboundContent) gobotlib.OutboundMessage {
	return gobotlib.OutboundMessage{ID: "m1:0", ReplyToID: "wamid.IN", Channel: whatsapp.Channel, To: testPhone, Body: body}
}

func TestSenderContract(t *testing.T) {
	srv, _ := graph(t, nil)
	gobotlibtest.RunSenderContract(t, func() gobotlib.Sender { return newSender(t, srv.URL) })
}

func TestSendText(t *testing.T) {
	srv, rec := graph(t, nil)
	s := newSender(t, srv.URL)
	if err := s.Send(context.Background(), msg(gobotlib.OutboundText{Body: "olá"})); err != nil {
		t.Fatal(err)
	}
	b := rec.last(t)
	if b["type"] != "text" || b["to"] != testPhone || b["messaging_product"] != "whatsapp" {
		t.Fatalf("body = %v", b)
	}
	if b["context"].(map[string]any)["message_id"] != "wamid.IN" {
		t.Fatalf("context = %v", b["context"])
	}
	if rec.auth != "Bearer "+testToken || rec.path != "/v26.0/PN1/messages" {
		t.Fatalf("auth=%q path=%q", rec.auth, rec.path)
	}
	c := s.Capabilities()
	if !c.Buttons || !c.Lists || !c.Templates || c.MaxTextLen != 4096 {
		t.Fatalf("caps = %+v", c)
	}
}

func TestSendLongTextSplits(t *testing.T) {
	srv, rec := graph(t, nil)
	s := newSender(t, srv.URL, whatsapp.WithAPIVersion("v30.0"))
	para := strings.Repeat("palavra ", 400) // 3200 caracteres
	text := para + "\n\n" + para
	if err := s.Send(context.Background(), msg(gobotlib.OutboundText{Body: text})); err != nil {
		t.Fatal(err)
	}
	if rec.count() != 2 {
		t.Fatalf("mensagens = %d", rec.count())
	}
	for i, b := range rec.bodies {
		body := b["text"].(map[string]any)["body"].(string)
		if len([]rune(body)) > 4096 || strings.HasPrefix(body, " ") || strings.HasSuffix(body, " ") {
			t.Fatalf("parte %d fora do limite ou mal cortada", i)
		}
		if i > 0 && b["context"] != nil {
			t.Fatal("só a primeira parte responde à mensagem de origem")
		}
	}
	if rec.path != "/v30.0/PN1/messages" {
		t.Fatal(rec.path)
	}
}

func btn(id, title string) gobotlib.Button { return gobotlib.Button{ID: id, Title: title} }

func TestSendButtonsListAndNumbered(t *testing.T) {
	srv, rec := graph(t, nil)
	s := newSender(t, srv.URL, whatsapp.WithListLabel("Escolher"))
	ctx := context.Background()

	if err := s.Send(ctx, msg(gobotlib.OutboundButtons{Body: "Confirma?", Buttons: []gobotlib.Button{btn("confirm", "Confirmar"), btn("edit", "Corrigir")}})); err != nil {
		t.Fatal(err)
	}
	b := rec.last(t)
	inter := b["interactive"].(map[string]any)
	if b["type"] != "interactive" || inter["type"] != "button" {
		t.Fatalf("botões: %v", b)
	}
	first := inter["action"].(map[string]any)["buttons"].([]any)[0].(map[string]any)["reply"].(map[string]any)
	if first["id"] != "confirm" || first["title"] != "Confirmar" {
		t.Fatalf("payload do botão = %v", first)
	}

	// 4 opções: não cabem em botões, viram lista.
	four := []gobotlib.Button{btn("a", "A"), btn("b", "B"), btn("c", "C"), btn("d", "D")}
	if err := s.Send(ctx, msg(gobotlib.OutboundButtons{Body: "Qual?", Buttons: four})); err != nil {
		t.Fatal(err)
	}
	inter = rec.last(t)["interactive"].(map[string]any)
	if inter["type"] != "list" || inter["action"].(map[string]any)["button"] != "Escolher" {
		t.Fatalf("lista: %v", inter)
	}

	// Título de 22 caracteres: não cabe em botão (20), cabe na lista (24).
	long := gobotlib.OutboundButtons{Body: "Qual?", Buttons: []gobotlib.Button{btn("a", strings.Repeat("x", 22))}}
	if err := s.Send(ctx, msg(long)); err != nil {
		t.Fatal(err)
	}
	if rec.last(t)["interactive"].(map[string]any)["type"] != "list" {
		t.Fatal("deveria ser lista")
	}

	// 11 opções: nem lista; cai para texto numerado sem perder opções.
	var many []gobotlib.Button
	for i := 0; i < 11; i++ {
		many = append(many, btn(string(rune('a'+i)), "Op "+string(rune('A'+i))))
	}
	if err := s.Send(ctx, msg(gobotlib.OutboundButtons{Body: "Escolha", Buttons: many})); err != nil {
		t.Fatal(err)
	}
	txt := rec.last(t)["text"].(map[string]any)["body"].(string)
	if rec.last(t)["type"] != "text" || !strings.Contains(txt, "1. Op A") || !strings.Contains(txt, "11. Op K") {
		t.Fatalf("numerado = %q", txt)
	}

	// Sem botões: texto simples.
	if err := s.Send(ctx, msg(gobotlib.OutboundButtons{Body: "só texto"})); err != nil || rec.last(t)["type"] != "text" {
		t.Fatalf("err=%v", err)
	}
}

func TestSendTemplate(t *testing.T) {
	srv, rec := graph(t, nil)
	s := newSender(t, srv.URL, whatsapp.WithTemplateLanguage("en_US"))
	if err := s.Send(context.Background(), msg(gobotlib.OutboundTemplate{Name: "lembrete", Params: []string{"Maria", "amanhã"}})); err != nil {
		t.Fatal(err)
	}
	tpl := rec.last(t)["template"].(map[string]any)
	if tpl["name"] != "lembrete" || tpl["language"].(map[string]any)["code"] != "en_US" {
		t.Fatalf("template = %v", tpl)
	}
	params := tpl["components"].([]any)[0].(map[string]any)["parameters"].([]any)
	if len(params) != 2 || params[0].(map[string]any)["text"] != "Maria" {
		t.Fatalf("params = %v", params)
	}
	if err := s.Send(context.Background(), msg(gobotlib.OutboundTemplate{Name: "sem_params"})); err != nil {
		t.Fatal(err)
	}
	if rec.last(t)["template"].(map[string]any)["components"] != nil {
		t.Fatal("sem parâmetros não leva components")
	}
}

func TestSendInvalidMessages(t *testing.T) {
	srv, rec := graph(t, nil)
	s := newSender(t, srv.URL)
	ctx := context.Background()
	for name, m := range map[string]gobotlib.OutboundMessage{
		"sem destinatário":  {Body: gobotlib.OutboundText{Body: "x"}},
		"texto vazio":       msg(gobotlib.OutboundText{Body: "  \n "}),
		"template sem nome": msg(gobotlib.OutboundTemplate{}),
		"sem conteúdo":      {To: "u"},
	} {
		if err := s.Send(ctx, m); !errors.Is(err, gobotlib.ErrInvalidMessage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if rec.count() != 0 {
		t.Fatal("mensagem inválida não deve ir à rede")
	}
}

func TestSendErrors(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		retryable bool
		outside   bool
	}{
		{"429", 429, `{"error":{"code":130429,"message":"Rate limit hit para 5511999990000"}}`, true, false},
		{"par de usuários", 400, `{"error":{"code":131056,"message":"x"}}`, true, false},
		{"500", 500, `bad gateway`, true, false},
		{"503 sem corpo", 503, ``, true, false},
		{"fora da janela", 400, `{"error":{"code":131047,"error_subcode":2,"message":"Re-engagement 5511999990000"}}`, false, true},
		{"token inválido", 401, `{"error":{"code":190,"message":"token TOKEN-SECRETO-123 expirado"}}`, false, false},
		{"payload inválido", 400, `{"error":{"code":100,"message":"x"}}`, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := graph(t, func(int) (int, string) { return c.status, c.body })
			err := newSender(t, srv.URL).Send(context.Background(), msg(gobotlib.OutboundText{Body: "oi"}))
			var ae *whatsapp.APIError
			if !errors.As(err, &ae) || ae.Status != c.status {
				t.Fatalf("err = %v", err)
			}
			if gobotlib.IsRetryable(err) != c.retryable || whatsapp.IsOutsideWindow(err) != c.outside {
				t.Fatalf("retryable=%v outside=%v", gobotlib.IsRetryable(err), whatsapp.IsOutsideWindow(err))
			}
			if s := err.Error(); strings.Contains(s, testPhone) || strings.Contains(s, testToken) {
				t.Fatalf("o erro vazou dado sensível: %q", s)
			}
		})
	}
	if whatsapp.IsOutsideWindow(errors.New("x")) {
		t.Fatal("erro comum não é janela vencida")
	}
	if got := (&whatsapp.APIError{Status: 400}).Error(); !strings.Contains(got, "400") {
		t.Fatal(got)
	}
}

func TestSendNetworkAndContext(t *testing.T) {
	srv, _ := graph(t, nil)
	s := newSender(t, srv.URL)
	srv.Close()
	err := s.Send(context.Background(), msg(gobotlib.OutboundText{Body: "oi"}))
	if err == nil || !gobotlib.IsRetryable(err) {
		t.Fatalf("queda de rede deve ser retryable: %v", err)
	}
	var ue *url.Error
	if errors.As(err, &ue) || strings.Contains(err.Error(), "http://") {
		t.Fatalf("o erro não deve repetir a URL: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Send(ctx, msg(gobotlib.OutboundText{Body: "oi"})); err == nil || gobotlib.IsRetryable(err) {
		t.Fatalf("cancelamento não é retryable: %v", err)
	}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // sem ler o corpo o servidor não percebe a conexão fechada
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer slow.Close()
	c := newSender(t, slow.URL, whatsapp.WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))
	if err := c.Send(context.Background(), msg(gobotlib.OutboundText{Body: "oi"})); !gobotlib.IsRetryable(err) {
		t.Fatalf("timeout deve ser retryable: %v", err)
	}
}

func TestSenderOptions(t *testing.T) {
	good := []whatsapp.SenderOption{whatsapp.WithAccessToken("t"), whatsapp.WithPhoneNumberID("p")}
	bad := map[string][]whatsapp.SenderOption{
		"sem token":    {whatsapp.WithPhoneNumberID("p")},
		"sem número":   {whatsapp.WithAccessToken("t")},
		"versão vazia": append([]whatsapp.SenderOption{whatsapp.WithAPIVersion("")}, good...),
		"cliente nulo": append([]whatsapp.SenderOption{whatsapp.WithHTTPClient(nil)}, good...),
		"rótulo longo": append([]whatsapp.SenderOption{whatsapp.WithListLabel(strings.Repeat("x", 21))}, good...),
		"url inválida": append([]whatsapp.SenderOption{whatsapp.WithBaseURL("::")}, good...),
		"url sem host": append([]whatsapp.SenderOption{whatsapp.WithBaseURL("ftp://x")}, good...),
	}
	for name, o := range bad {
		if _, err := whatsapp.NewSender(o...); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := whatsapp.NewSender(good...); err != nil {
		t.Fatal(err)
	}
}

// ---- webhook ----

type inboxFunc func(context.Context, gobotlib.InboundMessage) error

func (f inboxFunc) Submit(ctx context.Context, in gobotlib.InboundMessage) error { return f(ctx, in) }

func sign(body []byte) string {
	m := hmac.New(sha256.New, []byte(testSecret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func post(t *testing.T, h http.Handler, body []byte, sig string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/wh", strings.NewReader(string(body)))
	if sig != "" {
		r.Header.Set("X-Hub-Signature-256", sig)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newHook(t *testing.T, in gobotlib.Inbox, opts ...whatsapp.WebhookOption) *whatsapp.Webhook {
	t.Helper()
	opts = append([]whatsapp.WebhookOption{whatsapp.WithVerifyToken("verify"), whatsapp.WithAppSecret(testSecret)}, opts...)
	h, err := whatsapp.NewWebhook(in, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestWebhookVerify(t *testing.T) {
	h := newHook(t, inboxFunc(nil))
	get := func(q string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/wh?"+q, nil))
		return w
	}
	if w := get("hub.mode=subscribe&hub.verify_token=verify&hub.challenge=1158201444"); w.Code != 200 || w.Body.String() != "1158201444" {
		t.Fatalf("code=%d body=%q", w.Code, w.Body.String())
	}
	for _, q := range []string{"hub.mode=subscribe&hub.verify_token=errado&hub.challenge=1", "hub.mode=unsubscribe&hub.verify_token=verify&hub.challenge=1", "hub.challenge=1"} {
		if w := get(q); w.Code != http.StatusForbidden || strings.Contains(w.Body.String(), "1") && w.Body.String() == "1" {
			t.Fatalf("%q: code=%d", q, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/wh", nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatal(w.Code)
	}
}

func TestWebhookSignature(t *testing.T) {
	called := 0
	h := newHook(t, inboxFunc(func(context.Context, gobotlib.InboundMessage) error { called++; return nil }))
	body := fixture(t, "text")
	for name, sig := range map[string]string{"ausente": "", "sem prefixo": strings.TrimPrefix(sign(body), "sha256="), "hex inválido": "sha256=zz", "outra chave": "sha256=" + strings.Repeat("0", 64)} {
		if w := post(t, h, body, sig); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if called != 0 {
		t.Fatal("assinatura inválida não pode chegar ao Inbox")
	}
	if w := post(t, h, body, sign(body)); w.Code != 200 || called != 1 {
		t.Fatalf("code=%d called=%d", w.Code, called)
	}
	if w := post(t, h, append(body, ' '), sign(body)); w.Code != http.StatusUnauthorized {
		t.Fatal("corpo alterado depois de assinado")
	}
}

func TestWebhookConversion(t *testing.T) {
	cases := []struct {
		file    string
		want    gobotlib.Content
		payload string
		text    string
	}{
		{"text", gobotlib.Text{Body: "quero marcar uma consulta"}, "", "quero marcar uma consulta"},
		{"button_reply", gobotlib.ButtonReply{ID: "confirm", Title: "Confirmar"}, "confirm", "Confirmar"},
		{"list_reply", gobotlib.ListReply{ID: "row_2", Title: "Terça"}, "row_2", "Terça"},
		{"template_button", gobotlib.ButtonReply{ID: "lembrete_ok", Title: "Confirmo"}, "lembrete_ok", "Confirmo"},
		{"image", gobotlib.Media{MediaID: "MEDIA1", MIME: "image/jpeg", Caption: "minha receita"}, "", "minha receita"},
		{"error_131000", gobotlib.Unsupported{Detail: "payload com erro (unsupported)"}, "", ""},
	}
	for _, c := range cases {
		t.Run(c.file, func(t *testing.T) {
			var got []gobotlib.InboundMessage
			h := newHook(t, inboxFunc(func(_ context.Context, in gobotlib.InboundMessage) error { got = append(got, in); return nil }))
			body := fixture(t, c.file)
			if w := post(t, h, body, sign(body)); w.Code != 200 || len(got) != 1 {
				t.Fatalf("code=%d msgs=%d", w.Code, len(got))
			}
			in := got[0]
			if in.Content != c.want || in.Payload() != c.payload || in.PlainText() != c.text {
				t.Fatalf("content=%#v", in.Content)
			}
			if in.Channel != whatsapp.Channel || in.AccountID != "PN1" || in.From.ID != "5511900000001" || in.From.Name != "Maria" || in.Timestamp.IsZero() {
				t.Fatalf("in = %+v", in)
			}
			if in.ConversationKey() != "whatsapp:PN1:5511900000001" {
				t.Fatal(in.ConversationKey())
			}
		})
	}
	// ReplyToID vem de context.id.
	msgs, _, err := whatsapp.Parse(fixture(t, "text"))
	if err != nil || msgs[0].ReplyToID != "wamid.PREV" || msgs[0].ID != "wamid.TEXT1" {
		t.Fatalf("msgs=%+v err=%v", msgs, err)
	}
	// Reação é ignorada; localização vira Unsupported só com o tipo.
	msgs, _, _ = whatsapp.Parse(fixture(t, "reaction_and_location"))
	if len(msgs) != 1 || msgs[0].Content != (gobotlib.Unsupported{Detail: "location"}) {
		t.Fatalf("msgs = %+v", msgs)
	}
}

func TestWebhookStatusesAndErrors(t *testing.T) {
	var sts []whatsapp.Status
	var errs []error
	h := newHook(t, inboxFunc(func(context.Context, gobotlib.InboundMessage) error { t.Error("status não é mensagem"); return nil }),
		whatsapp.WithStatusHandler(func(_ context.Context, s whatsapp.Status) { sts = append(sts, s) }),
		whatsapp.WithErrorHandler(func(_ context.Context, e error) { errs = append(errs, e) }))
	body := fixture(t, "status")
	if w := post(t, h, body, sign(body)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if len(sts) != 2 || sts[0].State != "delivered" || sts[1].ErrorCode != 131047 || sts[0].MessageID != "wamid.OUT1" || sts[0].At.IsZero() {
		t.Fatalf("sts = %+v", sts)
	}
	bad := []byte(`{não é json`)
	if w := post(t, h, bad, sign(bad)); w.Code != 200 || len(errs) != 1 {
		t.Fatalf("code=%d errs=%v", w.Code, errs)
	}
	// Sem callbacks, o webhook segue funcionando.
	h2 := newHook(t, inboxFunc(func(context.Context, gobotlib.InboundMessage) error { return nil }))
	if w := post(t, h2, body, sign(body)); w.Code != 200 {
		t.Fatal(w.Code)
	}
	if w := post(t, h2, bad, sign(bad)); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestWebhookInboxFailures(t *testing.T) {
	body := fixture(t, "text")
	var errs []error
	transient := newHook(t, inboxFunc(func(context.Context, gobotlib.InboundMessage) error {
		return gobotlib.MarkRetryable(errors.New("fila fora"))
	}))
	if w := post(t, transient, body, sign(body)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("transitório deve ser 503, foi %d", w.Code)
	}
	permanent := newHook(t, inboxFunc(func(context.Context, gobotlib.InboundMessage) error { return gobotlib.ErrInvalidMessage }),
		whatsapp.WithErrorHandler(func(_ context.Context, e error) { errs = append(errs, e) }))
	if w := post(t, permanent, body, sign(body)); w.Code != 200 || len(errs) != 1 || !errors.Is(errs[0], gobotlib.ErrInvalidMessage) {
		t.Fatalf("code=%d errs=%v", w.Code, errs)
	}
	if strings.Contains(errs[0].Error(), "consulta") {
		t.Fatal("o erro não pode conter o texto do usuário")
	}
	// Sem handler de erro, ainda responde 200.
	quiet := newHook(t, inboxFunc(func(context.Context, gobotlib.InboundMessage) error { return gobotlib.ErrInvalidMessage }))
	if w := post(t, quiet, body, sign(body)); w.Code != 200 {
		t.Fatal(w.Code)
	}
}

func TestWebhookBodyLimitAndOptions(t *testing.T) {
	h := newHook(t, inboxFunc(nil), whatsapp.WithMaxBodyBytes(10))
	body := fixture(t, "text")
	if w := post(t, h, body, sign(body)); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(w.Code)
	}
	in := inboxFunc(nil)
	for name, o := range map[string][]whatsapp.WebhookOption{
		"sem token":  {whatsapp.WithAppSecret("s")},
		"sem secret": {whatsapp.WithVerifyToken("v")},
		"limite":     {whatsapp.WithVerifyToken("v"), whatsapp.WithAppSecret("s"), whatsapp.WithMaxBodyBytes(0)},
	} {
		if _, err := whatsapp.NewWebhook(in, o...); !errors.Is(err, gobotlib.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := whatsapp.NewWebhook(nil, whatsapp.WithVerifyToken("v"), whatsapp.WithAppSecret("s")); !errors.Is(err, gobotlib.ErrInvalidConfig) {
		t.Error("inbox nulo")
	}
}

func TestWebhookInvalidMessagesAreSkipped(t *testing.T) {
	body := []byte(`{"entry":[{"changes":[{"value":{"metadata":{"phone_number_id":"PN1"},"messages":[{"id":"","from":"u","type":"text"},{"id":"w1","from":"","type":"text"},{"id":"w2","from":"u","type":"image"},{"id":"w3","from":"u","type":"interactive","interactive":{"type":"nfm_reply"}}]}}]}]}`)
	msgs, _, err := whatsapp.Parse(body)
	if err != nil || len(msgs) != 2 {
		t.Fatalf("msgs=%+v err=%v", msgs, err)
	}
	if msgs[0].Content != (gobotlib.Unsupported{Detail: "image"}) || msgs[1].Content != (gobotlib.Unsupported{Detail: "interactive nfm_reply"}) {
		t.Fatalf("msgs = %+v", msgs)
	}
	if !msgs[0].Timestamp.IsZero() {
		t.Fatal("timestamp ausente deve ficar zerado")
	}
	for _, typ := range []string{"video", "audio", "document", "sticker"} {
		b := []byte(`{"entry":[{"changes":[{"value":{"messages":[{"id":"w","from":"u","type":"` + typ + `","` + typ + `":{"id":"M","mime_type":"x/y"}}]}}]}]}`)
		m, _, _ := whatsapp.Parse(b)
		if len(m) != 1 || m[0].Content != (gobotlib.Media{MediaID: "M", MIME: "x/y"}) {
			t.Errorf("%s: %+v", typ, m)
		}
	}
}
