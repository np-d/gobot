package whatsapp

import (
	"errors"
	"fmt"
)

// APIError é um erro devolvido pela Graph API. Guarda só os códigos numéricos:
// a mensagem da Meta pode conter dados do usuário e nunca é copiada.
type APIError struct {
	// Status é o status HTTP.
	Status int
	// Code e Subcode são os códigos de erro da Meta (0 se ausentes).
	Code, Subcode int
}

// Error implementa error.
func (e *APIError) Error() string {
	if e.Code == 0 {
		return fmt.Sprintf("whatsapp: erro da API (status %d)", e.Status)
	}
	return fmt.Sprintf("whatsapp: erro da API (status %d, código %d)", e.Status, e.Code)
}

// transientCodes são os códigos de erro da Meta que valem nova tentativa:
// limite de chamadas ou de vazão, falha interna e serviço indisponível.
var transientCodes = map[int]bool{4: true, 17: true, 32: true, 613: true, 80007: true, 130429: true, 131000: true, 131016: true, 131056: true}

// Retryable implementa gobotlib.Retryable: 429, 5xx e os códigos transitórios.
func (e *APIError) Retryable() bool {
	return e.Status == 429 || e.Status >= 500 || transientCodes[e.Code]
}

// OutsideWindow informa se a Meta recusou a mensagem por estar fora da janela
// de 24 horas (código 131047): só um template aprovado pode ser enviado.
func (e *APIError) OutsideWindow() bool { return e.Code == 131047 }

// IsOutsideWindow informa se err (ou um erro encadeado) é um APIError de janela
// de 24 horas vencida. A aplicação deve então enviar um template.
func IsOutsideWindow(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.OutsideWindow()
}
