package validate_test

import (
	"regexp"
	"testing"

	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/form/validate"
)

func TestValidators(t *testing.T) {
	tests := []struct {
		name string
		fn   func() (string, error)
		want string
		key  string
	}{
		{"email ok", func() (string, error) { return validate.Email(" A@B.com ") }, "a@b.com", ""},
		{"email sem ponto", func() (string, error) { return validate.Email("a@b") }, "", "error.email_invalid"},
		{"email nome", func() (string, error) { return validate.Email("Fulano <a@b.com>") }, "", "error.email_invalid"},
		{"cpf ok", func() (string, error) { return validate.CPF("529.982.247-25") }, "52998224725", ""},
		{"cpf repetido", func() (string, error) { return validate.CPF("00000000000") }, "", "error.cpf_invalid"},
		{"cpf curto", func() (string, error) { return validate.CPF("123") }, "", "error.cpf_invalid"},
		{"minlen", func() (string, error) { return validate.MinLen(3)("ab") }, "", "error.too_short"},
		{"minlen ok", func() (string, error) { return validate.MinLen(2)("ab") }, "ab", ""},
		{"maxlen", func() (string, error) { return validate.MaxLen(1)("ab") }, "", "error.too_long"},
		{"maxlen ok", func() (string, error) { return validate.MaxLen(2)("ab") }, "ab", ""},
		{"regexp", func() (string, error) { return validate.Regexp(regexp.MustCompile(`^\d+$`), "error.x")("a") }, "", "error.x"},
		{"regexp ok", func() (string, error) { return validate.Regexp(regexp.MustCompile(`^\d+$`), "error.x")("12") }, "12", ""},
		{"range string", func() (string, error) { return validate.Range("b", "d")("a") }, "", "error.out_of_range"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.fn()
			if tc.key == "" {
				if err != nil || got != tc.want {
					t.Fatalf("got %q, %v", got, err)
				}
				return
			}
			if form.ErrorKey(err) != tc.key {
				t.Fatalf("key = %q, err = %v", form.ErrorKey(err), err)
			}
		})
	}
	if v, err := validate.Range(1, 3)(2); err != nil || v != 2 {
		t.Fatal(v, err)
	}
}
