package validate_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/form/validate"
	"github.com/np-d/gobotlib/internal/domain"
)

func TestCNPJ(t *testing.T) {
	tests := []struct {
		name, in, want, key string
	}{
		{"numérico com máscara", "11.222.333/0001-81", "11222333000181", ""},
		{"numérico sem máscara", "11222333000181", "11222333000181", ""},
		{"alfanumérico", "12.ABC.345/01DE-35", "12ABC34501DE35", ""},
		{"alfanumérico minúsculo", "12abc34501de35", "12ABC34501DE35", ""},
		{"dv errado", "11.222.333/0001-82", "", "error.cnpj_invalid"},
		{"repetido", "00000000000000", "", "error.cnpj_invalid"},
		{"curto", "123", "", "error.cnpj_invalid"},
		{"letra no dv", "11222333000A81", "", "error.cnpj_invalid"},
		{"caractere inválido", "11.222.333/0001-8!", "", "error.cnpj_invalid"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validate.CNPJ(tc.in)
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
}

func TestCEP(t *testing.T) {
	for in, want := range map[string]string{"01310-100": "01310100", "01310100": "01310100", " 01.310-100 ": "01310100"} {
		if got, err := validate.CEP(in); err != nil || got != want {
			t.Fatalf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"1234", "123456789", "0131A-100", ""} {
		if _, err := validate.CEP(in); form.ErrorKey(err) != "error.cep_invalid" {
			t.Fatalf("%q: %v", in, err)
		}
	}
}

func newViaCEP(t *testing.T, h http.HandlerFunc, opts ...validate.ViaCEPOption) (func(string) (string, error), *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	fn, err := validate.ViaCEP(append([]validate.ViaCEPOption{validate.WithViaCEPBaseURL(srv.URL)}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	return fn, &calls
}

func TestViaCEP(t *testing.T) {
	ok := func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/01310100/json/" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"cep":"01310-100","logradouro":"Avenida Paulista"}`))
	}
	t.Run("existe", func(t *testing.T) {
		fn, _ := newViaCEP(t, ok)
		if got, err := fn("01310-100"); err != nil || got != "01310100" {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("formato inválido não consulta", func(t *testing.T) {
		fn, calls := newViaCEP(t, ok)
		if _, err := fn("123"); form.ErrorKey(err) != "error.cep_invalid" || calls.Load() != 0 {
			t.Fatalf("err = %v, calls = %d", err, calls.Load())
		}
	})
	for name, body := range map[string]string{"erro bool": `{"erro":true}`, "erro string": `{"erro":"true"}`} {
		t.Run("não encontrado "+name, func(t *testing.T) {
			fn, _ := newViaCEP(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
			if _, err := fn("01310100"); form.ErrorKey(err) != "error.cep_not_found" {
				t.Fatal(err)
			}
		})
	}
	t.Run("erro false conta como existente", func(t *testing.T) {
		fn, _ := newViaCEP(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"erro":false}`)) })
		if _, err := fn("01310100"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("erro de tipo inesperado conta como existente", func(t *testing.T) {
		fn, _ := newViaCEP(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"erro":1}`)) })
		if _, err := fn("01310100"); err != nil {
			t.Fatal(err)
		}
	})
}

func TestViaCEPUnavailable(t *testing.T) {
	failures := map[string]http.HandlerFunc{
		"status 500": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) },
		"status 400": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(400) },
		"json ruim":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html>`)) },
		"lento": func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
		},
	}
	for name, h := range failures {
		t.Run(name+" aceita por padrão", func(t *testing.T) {
			fn, _ := newViaCEP(t, h, validate.WithViaCEPTimeout(50*time.Millisecond))
			if got, err := fn("01310-100"); err != nil || got != "01310100" {
				t.Fatalf("got %q, %v", got, err)
			}
		})
		t.Run(name+" estrito recusa", func(t *testing.T) {
			fn, _ := newViaCEP(t, h, validate.WithViaCEPTimeout(50*time.Millisecond), validate.WithViaCEPStrict())
			_, err := fn("01310-100")
			if form.ErrorKey(err) != "error.cep_unavailable" || strings.Contains(err.Error(), "01310") {
				t.Fatalf("err = %v", err)
			}
		})
	}
	t.Run("rede fora do ar", func(t *testing.T) {
		srv := httptest.NewServer(http.NotFoundHandler())
		url := srv.URL
		srv.Close()
		fn, err := validate.ViaCEP(validate.WithViaCEPBaseURL(url), validate.WithViaCEPStrict())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fn("01310100"); form.ErrorKey(err) != "error.cep_unavailable" {
			t.Fatal(err)
		}
	})
	t.Run("url inválida", func(t *testing.T) {
		fn, err := validate.ViaCEP(validate.WithViaCEPBaseURL("http://[::1"), validate.WithViaCEPStrict())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fn("01310100"); form.ErrorKey(err) != "error.cep_unavailable" {
			t.Fatal(err)
		}
	})
}

func TestViaCEPOptions(t *testing.T) {
	if _, err := validate.ViaCEP(validate.WithViaCEPBaseURL("")); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := validate.ViaCEP(validate.WithViaCEPTimeout(0)); !errors.Is(err, domain.ErrInvalidConfig) {
		t.Fatal(err)
	}
	if _, err := validate.ViaCEP(validate.WithViaCEPHTTPClient(&http.Client{})); err != nil {
		t.Fatal(err)
	}
}
