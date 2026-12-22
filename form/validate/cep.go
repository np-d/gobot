package validate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/internal/domain"
)

// CEP confere o formato do CEP (8 dígitos, com ou sem hífen) e o normaliza para
// 8 dígitos. Não consulta a rede; para checar a existência use ViaCEP.
func CEP(s string) (string, error) {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == '-' || r == '.' || r == ' ':
		default:
			return s, form.NewValidationError("error.cep_invalid", "CEP inválido")
		}
	}
	if b.Len() != 8 {
		return s, form.NewValidationError("error.cep_invalid", "CEP inválido")
	}
	return b.String(), nil
}

// DefaultViaCEPBaseURL é o endereço padrão do serviço ViaCEP; troque-o com
// WithViaCEPBaseURL se o serviço mudar de endereço.
const DefaultViaCEPBaseURL = "https://viacep.com.br"

// ViaCEPOption configura o validador criado por ViaCEP.
type ViaCEPOption func(*viaCEP)

type viaCEP struct {
	baseURL string
	client  *http.Client
	timeout time.Duration
	strict  bool
}

// WithViaCEPBaseURL troca o endereço do serviço (padrão: DefaultViaCEPBaseURL).
func WithViaCEPBaseURL(u string) ViaCEPOption { return func(v *viaCEP) { v.baseURL = u } }

// WithViaCEPHTTPClient define o cliente HTTP usado nas consultas.
func WithViaCEPHTTPClient(c *http.Client) ViaCEPOption { return func(v *viaCEP) { v.client = c } }

// WithViaCEPTimeout limita cada consulta (padrão: 3s).
func WithViaCEPTimeout(d time.Duration) ViaCEPOption { return func(v *viaCEP) { v.timeout = d } }

// WithViaCEPStrict recusa o CEP (error.cep_unavailable) quando o serviço está
// fora do ar. Sem esta opção, a indisponibilidade aceita o CEP já validado no
// formato, para um problema de terceiros não travar o cadastro.
func WithViaCEPStrict() ViaCEPOption { return func(v *viaCEP) { v.strict = true } }

// ViaCEP devolve um validador que confere o formato (como CEP) e consulta o
// serviço ViaCEP para ver se o CEP existe (error.cep_not_found se não existir).
// O endereço devolvido é descartado: o validador só confirma a existência.
//
// A assinatura de form.Validate não recebe ctx, então cada consulta usa um
// contexto próprio limitado por WithViaCEPTimeout. O CEP é enviado ao serviço
// externo; ele nunca aparece em erros.
func ViaCEP(opts ...ViaCEPOption) (func(string) (string, error), error) {
	v := &viaCEP{baseURL: DefaultViaCEPBaseURL, timeout: 3 * time.Second}
	for _, o := range opts {
		o(v)
	}
	if v.client == nil {
		v.client = &http.Client{}
	}
	v.baseURL = strings.TrimRight(v.baseURL, "/")
	if v.baseURL == "" || v.timeout <= 0 {
		return nil, fmt.Errorf("validate: viacep: %w", domain.ErrInvalidConfig)
	}
	return v.validate, nil
}

func (v *viaCEP) validate(s string) (string, error) {
	cep, err := CEP(s)
	if err != nil {
		return s, err
	}
	found, err := v.lookup(cep)
	switch {
	case err == nil && !found:
		return s, form.NewValidationError("error.cep_not_found", "CEP não encontrado")
	case err != nil && v.strict:
		return s, form.NewValidationError("error.cep_unavailable", "não foi possível consultar o CEP")
	}
	return cep, nil
}

// lookup informa se o CEP existe; qualquer falha de rede ou resposta
// inesperada vira erro (sem citar o CEP).
func (v *viaCEP) lookup(cep string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), v.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.baseURL+"/ws/"+cep+"/json/", nil)
	if err != nil {
		return false, errors.New("validate: viacep: requisição inválida")
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return false, errors.New("validate: viacep: falha de rede")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("validate: viacep: status %d", resp.StatusCode)
	}
	var out struct {
		Erro any `json:"erro"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&out); err != nil {
		return false, errors.New("validate: viacep: resposta ilegível")
	}
	switch e := out.Erro.(type) {
	case nil:
		return true, nil
	case bool:
		return !e, nil
	case string:
		return e != "true", nil
	}
	return true, nil
}
