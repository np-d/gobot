// Package validate traz validadores prontos para form.Validate.
//
// Cada validador recebe o valor já convertido para o tipo do campo e devolve o
// valor normalizado ou um *form.ValidationError com a chave da mensagem do
// catálogo (ex.: "error.email_invalid").
package validate

import (
	"cmp"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/np-d/gobotlib/form"
)

// Email valida e normaliza (minúsculas) um endereço de e-mail.
func Email(s string) (string, error) {
	s = strings.TrimSpace(s)
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || !strings.Contains(s[strings.LastIndex(s, "@"):], ".") {
		return s, form.NewValidationError("error.email_invalid", "e-mail inválido")
	}
	return strings.ToLower(s), nil
}

// CPF valida o CPF (dígitos verificadores) e o normaliza para 11 dígitos.
func CPF(s string) (string, error) {
	var d []int
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			d = append(d, int(r-'0'))
		case r == '.' || r == '-' || r == ' ':
		default:
			return s, form.NewValidationError("error.cpf_invalid", "CPF inválido")
		}
	}
	bad := form.NewValidationError("error.cpf_invalid", "CPF inválido")
	if len(d) != 11 {
		return s, bad
	}
	same := true
	for _, x := range d[1:] {
		if x != d[0] {
			same = false
		}
	}
	if same {
		return s, bad
	}
	for n := 9; n < 11; n++ {
		sum := 0
		for i := 0; i < n; i++ {
			sum += d[i] * (n + 1 - i)
		}
		dv := sum * 10 % 11 % 10
		if d[n] != dv {
			return s, bad
		}
	}
	var b strings.Builder
	for _, x := range d {
		b.WriteByte(byte('0' + x))
	}
	return b.String(), nil
}

// MinLen exige ao menos n caracteres.
func MinLen(n int) func(string) (string, error) {
	return func(s string) (string, error) {
		if utf8.RuneCountInString(s) < n {
			return s, form.NewValidationError("error.too_short", fmt.Sprintf("mínimo de %d caracteres", n))
		}
		return s, nil
	}
}

// MaxLen aceita no máximo n caracteres.
func MaxLen(n int) func(string) (string, error) {
	return func(s string) (string, error) {
		if utf8.RuneCountInString(s) > n {
			return s, form.NewValidationError("error.too_long", fmt.Sprintf("máximo de %d caracteres", n))
		}
		return s, nil
	}
}

// Regexp exige que o texto case com a expressão; key é a chave do erro.
func Regexp(re *regexp.Regexp, key string) func(string) (string, error) {
	return func(s string) (string, error) {
		if !re.MatchString(s) {
			return s, form.NewValidationError(key, "formato inválido")
		}
		return s, nil
	}
}

// Range exige min <= valor <= max, para qualquer tipo ordenado (int, float, string).
func Range[T cmp.Ordered](min, max T) func(T) (T, error) {
	return func(v T) (T, error) {
		if v < min || v > max {
			return v, form.NewValidationError("error.out_of_range", fmt.Sprintf("fora do intervalo %v a %v", min, max))
		}
		return v, nil
	}
}
