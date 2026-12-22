package form

import (
	"strings"
	"unicode"

	"github.com/np-d/gobotlib/decision"
)

func normalize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range strings.ToLower(s) {
		if unicode.IsSpace(r) {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func digitGroups(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, strings.TrimLeft(cur.String(), "0")+"|")
			cur.Reset()
		}
	}
	for _, r := range s {
		if r >= '0' && r <= '9' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func matches(value, text string, temporal bool) bool {
	nv, nt := normalize(value), normalize(text)
	if nv != "" && strings.Contains(nt, nv) {
		return true
	}
	dv, dt := digits(value), digits(text)
	if !temporal && dv != "" && strings.Contains(dt, dv) {
		return true
	}
	if temporal {
		g := digitGroups(text)
		for _, v := range digitGroups(value) {
			for _, t := range g {
				if v == t && v != "|" {
					return true
				}
			}
		}
	}
	return false
}

// Anchor confere que o valor extraído saiu do texto do usuário (ancoragem).
//
// Com Span, o trecho apontado precisa existir na mensagem e corresponder ao
// valor. Sem Span, vale a substring normalizada ou, para valores numéricos, os
// dígitos normalizados. Para datas, horas e durações (cujo valor normalizado
// raramente aparece literalmente na mensagem), basta que algum grupo numérico
// do valor apareça no texto.
func Anchor(kind decision.ExtractKind, value, userText string, span *decision.Span) bool {
	temporal := kind == decision.ExtractDate || kind == decision.ExtractTime || kind == decision.ExtractDateTime || kind == decision.ExtractDuration
	if strings.TrimSpace(value) == "" {
		return false
	}
	if span != nil {
		piece := span.Text
		if piece == "" && span.Start >= 0 && span.End <= len(userText) && span.Start < span.End {
			piece = userText[span.Start:span.End]
		}
		if piece == "" || !strings.Contains(normalize(userText), normalize(piece)) {
			return false
		}
		return matches(value, piece, temporal)
	}
	return matches(value, userText, temporal)
}
