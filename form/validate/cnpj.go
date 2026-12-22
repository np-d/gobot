package validate

import (
	"strings"

	"github.com/np-d/gobotlib/form"
)

var (
	cnpjWeights1 = [12]int{5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
	cnpjWeights2 = [13]int{6, 5, 4, 3, 2, 9, 8, 7, 6, 5, 4, 3, 2}
)

// CNPJ valida o CNPJ (dígitos verificadores) e o normaliza para 14 caracteres,
// sem pontuação. Aceita o CNPJ numérico e o alfanumérico (a partir de 2026): as
// 12 primeiras posições podem ter letras e as duas últimas são sempre dígitos.
func CNPJ(s string) (string, error) {
	bad := form.NewValidationError("error.cnpj_invalid", "CNPJ inválido")
	var v []int
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'Z':
			v = append(v, int(r-'0'))
			b.WriteRune(r)
		case r == '.' || r == '/' || r == '-' || r == ' ':
		default:
			return s, bad
		}
	}
	if len(v) != 14 || v[12] > 9 || v[13] > 9 {
		return s, bad
	}
	same := true
	for _, x := range v[1:] {
		if x != v[0] {
			same = false
		}
	}
	if same {
		return s, bad
	}
	if v[12] != cnpjDigit(v[:12], cnpjWeights1[:]) || v[13] != cnpjDigit(v[:13], cnpjWeights2[:]) {
		return s, bad
	}
	return b.String(), nil
}

// cnpjDigit calcula um dígito verificador; v tem o mesmo tamanho de w.
func cnpjDigit(v, w []int) int {
	sum := 0
	for i, x := range v {
		sum += x * w[i]
	}
	if r := sum % 11; r >= 2 {
		return 11 - r
	}
	return 0
}
