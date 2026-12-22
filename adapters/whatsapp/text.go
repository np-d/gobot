package whatsapp

import (
	"strings"
	"unicode/utf8"
)

// splitText divide s em partes de até max caracteres (runas), preferindo cortar
// em parágrafo, depois em linha, depois em espaço, e só no limite exato quando
// uma única palavra é maior que max. Nunca perde texto.
func splitText(s string, max int) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var out []string
	for utf8.RuneCountInString(s) > max {
		cut := byteOffset(s, max)
		window := s[:cut]
		at := -1
		for _, sep := range []string{"\n\n", "\n", " "} {
			if i := strings.LastIndex(window, sep); i > 0 {
				at = i
				break
			}
		}
		if at < 0 {
			at = cut
		}
		out = append(out, strings.TrimRight(s[:at], " \n"))
		s = strings.TrimLeft(s[at:], " \n")
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

// byteOffset devolve o deslocamento em bytes do n-ésimo caractere de s.
func byteOffset(s string, n int) int {
	i := 0
	for range n {
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return i
}

func runes(s string) int { return utf8.RuneCountInString(s) }
