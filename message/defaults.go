package message

// Defaults devolve os textos padrão (pt-BR) das chaves usadas internamente
// pela lib. A aplicação pode sobrescrevê-los no catálogo. Uma nova cópia do
// mapa é devolvida a cada chamada.
func Defaults() map[string]string {
	return map[string]string{
		"confirm.summary":        "Confira seus dados:\n{summary}\n\nEstá tudo certo?",
		"confirm.done":           "Pronto! Seus dados foram registrados.",
		"confirm.use_buttons":    "Use os botões para confirmar, corrigir ou cancelar.",
		"confirm.value":          "Entendi {field} como \"{value}\". Está correto?",
		"confirm.cancel":         "Tem certeza de que quer cancelar? Os dados informados serão descartados.",
		"confirm.cancel_kept":    "Certo, vamos continuar.",
		"cancelled":              "Tudo bem, cancelei. Quando quiser recomeçar, é só chamar.",
		"edit.which":             "Qual campo você quer corrigir?",
		"handoff.human":          "Vou encaminhar você para um atendente humano.",
		"handoff.offer":          "Não consegui entender suas respostas. Vou chamar um atendente humano para ajudar.",
		"info.out_of_scope":      "Só consigo ajudar com este atendimento.",
		"info.no_answer":         "Não encontrei essa informação agora.",
		"info.help":              "Responda à pergunta atual ou diga \"cancelar\" para encerrar.",
		"info.no_flow":           "Não consegui iniciar um atendimento para essa mensagem.",
		"info.retry":             "Não entendi. Pode repetir?",
		"info.session_closed":    "Esse atendimento já foi encerrado. Envie uma mensagem para começar de novo.",
		"info.unsupported":       "Só consigo ler mensagens de texto por enquanto.",
		"button.confirm":         "Confirmar",
		"button.edit":            "Corrigir",
		"button.cancel":          "Cancelar",
		"button.yes":             "Sim",
		"button.no":              "Não",
		"error.invalid_value":    "Não consegui entender esse valor. Pode tentar de novo?",
		"error.empty":            "A resposta veio vazia. Pode tentar de novo?",
		"error.invalid_int":      "Preciso de um número inteiro.",
		"error.invalid_number":   "Preciso de um número.",
		"error.invalid_bool":     "Responda sim ou não.",
		"error.invalid_date":     "Essa data não parece válida. Use o formato dia/mês/ano.",
		"error.invalid_time":     "Essa hora não parece válida. Use o formato 14:30.",
		"error.invalid_duration": "Essa duração não parece válida.",
		"error.invalid_option":   "Escolha uma das opções oferecidas.",
		"error.email_invalid":    "Esse e-mail não parece válido.",
		"error.cpf_invalid":      "Esse CPF não parece válido.",
		"error.cnpj_invalid":     "Esse CNPJ não parece válido.",
		"error.cep_invalid":      "Esse CEP não parece válido.",
		"error.cep_not_found":    "Não encontrei esse CEP. Pode conferir?",
		"error.cep_unavailable":  "Não consegui consultar o CEP agora. Pode tentar de novo?",
		"error.too_short":        "Essa resposta ficou curta demais.",
		"error.too_long":         "Essa resposta ficou longa demais.",
		"error.out_of_range":     "Esse valor está fora do intervalo permitido.",
	}
}
