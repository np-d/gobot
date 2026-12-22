package whatsapp

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/np-d/gobotlib"
)

func (s *Sender) base(out gobotlib.OutboundMessage) map[string]any {
	return map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": out.To}
}

// build traduz a mensagem em uma ou mais requisições da Cloud API. O segundo
// retorno é o tipo enviado ("text", "buttons", "list", "numbered", "template").
func (s *Sender) build(out gobotlib.OutboundMessage) ([]map[string]any, string, error) {
	if out.To == "" {
		return nil, "", fmt.Errorf("%w: mensagem sem destinatário", gobotlib.ErrInvalidMessage)
	}
	var reqs []map[string]any
	var kind string
	switch b := out.Body.(type) {
	case gobotlib.OutboundText:
		reqs, kind = s.texts(out, b.Body), "text"
	case gobotlib.OutboundButtons:
		reqs, kind = s.buttons(out, b)
	case gobotlib.OutboundTemplate:
		r, err := s.template(out, b)
		if err != nil {
			return nil, "", err
		}
		reqs, kind = []map[string]any{r}, "template"
	default:
		return nil, "", fmt.Errorf("%w: conteúdo de saída %T não suportado pelo WhatsApp", gobotlib.ErrInvalidMessage, out.Body)
	}
	if len(reqs) == 0 {
		return nil, "", fmt.Errorf("%w: mensagem vazia", gobotlib.ErrInvalidMessage)
	}
	if out.ReplyToID != "" {
		reqs[0]["context"] = map[string]string{"message_id": out.ReplyToID}
	}
	return reqs, kind, nil
}

func (s *Sender) texts(out gobotlib.OutboundMessage, body string) []map[string]any {
	var reqs []map[string]any
	for _, part := range splitText(body, MaxTextLen) {
		r := s.base(out)
		r["type"] = "text"
		r["text"] = map[string]any{"body": part, "preview_url": false}
		reqs = append(reqs, r)
	}
	return reqs
}

func fitsButtons(b gobotlib.OutboundButtons) bool {
	if n := len(b.Buttons); n < 1 || n > MaxButtons || b.Body == "" || runes(b.Body) > maxButtonBody {
		return false
	}
	seen := map[string]bool{}
	for _, x := range b.Buttons {
		if x.ID == "" || runes(x.ID) > maxButtonID || x.Title == "" || runes(x.Title) > maxButtonTitle || seen[x.Title] {
			return false
		}
		seen[x.Title] = true
	}
	return true
}

func fitsList(b gobotlib.OutboundButtons) bool {
	if n := len(b.Buttons); n < 1 || n > MaxListRows || b.Body == "" || runes(b.Body) > maxListBody {
		return false
	}
	seen := map[string]bool{}
	for _, x := range b.Buttons {
		if x.ID == "" || runes(x.ID) > maxRowID || x.Title == "" || runes(x.Title) > maxRowTitle || seen[x.ID] {
			return false
		}
		seen[x.ID] = true
	}
	return true
}

// buttons escolhe a apresentação: botões de resposta (até 3), lista (até 10) ou,
// só se o menu não cabe em nenhum dos dois, texto numerado.
func (s *Sender) buttons(out gobotlib.OutboundMessage, b gobotlib.OutboundButtons) ([]map[string]any, string) {
	if len(b.Buttons) == 0 {
		return s.texts(out, b.Body), "text"
	}
	switch {
	case fitsButtons(b):
		rows := make([]map[string]any, 0, len(b.Buttons))
		for _, x := range b.Buttons {
			rows = append(rows, map[string]any{"type": "reply", "reply": map[string]string{"id": x.ID, "title": x.Title}})
		}
		r := s.base(out)
		r["type"] = "interactive"
		r["interactive"] = map[string]any{
			"type": "button", "body": map[string]string{"text": b.Body},
			"action": map[string]any{"buttons": rows},
		}
		return []map[string]any{r}, "buttons"
	case fitsList(b):
		rows := make([]map[string]string, 0, len(b.Buttons))
		for _, x := range b.Buttons {
			rows = append(rows, map[string]string{"id": x.ID, "title": x.Title})
		}
		r := s.base(out)
		r["type"] = "interactive"
		r["interactive"] = map[string]any{
			"type": "list", "body": map[string]string{"text": b.Body},
			"action": map[string]any{"button": s.listLabel, "sections": []map[string]any{{"title": s.listLabel, "rows": rows}}},
		}
		return []map[string]any{r}, "list"
	}
	var sb strings.Builder
	sb.WriteString(b.Body)
	sb.WriteString("\n")
	for i, x := range b.Buttons {
		sb.WriteString("\n" + strconv.Itoa(i+1) + ". " + x.Title)
	}
	return s.texts(out, sb.String()), "numbered"
}

func (s *Sender) template(out gobotlib.OutboundMessage, t gobotlib.OutboundTemplate) (map[string]any, error) {
	if t.Name == "" {
		return nil, fmt.Errorf("%w: template sem nome", gobotlib.ErrInvalidMessage)
	}
	tpl := map[string]any{"name": t.Name, "language": map[string]string{"code": s.language}}
	if len(t.Params) > 0 {
		ps := make([]map[string]string, 0, len(t.Params))
		for _, p := range t.Params {
			ps = append(ps, map[string]string{"type": "text", "text": p})
		}
		tpl["components"] = []map[string]any{{"type": "body", "parameters": ps}}
	}
	r := s.base(out)
	r["type"] = "template"
	r["template"] = tpl
	return r, nil
}
