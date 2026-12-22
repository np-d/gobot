package decision

import "github.com/np-d/gobotlib/internal/domain"

// FieldSpec é a visão que a camada de decisão tem de um campo do form.
type FieldSpec struct {
	Name     string
	Describe string
	Extract  ExtractSpec
	// Options, quando não vazio, indica um campo de opções fechadas (OneOf):
	// a pergunta de extração vira um Choice.
	Options []Option
	Bands   Bands
}

// FormSpec é a visão do form usada pela camada de decisão. É implementada por
// form.Form, que declara apenas os campos usados pelo motor decisório.
type FormSpec interface {
	// Name devolve o nome do form.
	Name() string
	// DecisionFields devolve, em ordem, os campos usados pela camada de decisão.
	DecisionFields() []FieldSpec
}

// Chaves das perguntas de fluxo (não são de campo). As faixas delas são
// declaradas no fluxo com flow.WithDecisionBands.
const (
	// QRoute é o Choice que escolhe a ação (papel Router).
	QRoute = "rota"
	// QHasValue é o Noul "a mensagem traz o valor do campo atual?" (Router).
	QHasValue = "tem_valor_campo_atual"
	// QFieldToFix é o Choice que escolhe o campo a corrigir (Router).
	QFieldToFix = "campo_a_corrigir"
	// QFrustration é o Score de frustração do usuário (Router).
	QFrustration = "frustracao"
	// QExactValue é o Noul "a mensagem é exatamente o valor pedido?", usado
	// pela política hybrid.ByDecision (Router).
	QExactValue = "mensagem_e_o_valor"
	// QPreservesFacts é o Noul do Tailor (Verifier).
	QPreservesFacts = "texto_preserva_fatos"
	// PrefixExtract prefixa as perguntas de extração: extrai_{campo} (Extractor).
	PrefixExtract = "extrai_"
	// PrefixVerify prefixa as perguntas de verificação: confirma_{campo} (Verifier).
	PrefixVerify = "confirma_"
)

// FlowQuestionKeys são as perguntas de fluxo exigidas dos fluxos guiados.
func FlowQuestionKeys() []string { return []string{QRoute, QHasValue, QFieldToFix, QFrustration} }

// Ações do Choice "rota" (seção 12.8). "Confirmar" nunca é uma opção.
const (
	ActionAnswerField = "responder_campo"
	ActionDoubt       = "duvida"
	ActionFixField    = "corrigir_campo"
	ActionCancel      = "cancelar"
	ActionHuman       = "falar_com_humano"
	ActionOutOfScope  = "fora_de_escopo"
	ActionOpenTask    = "tarefa_aberta"
)

// FrustrationLevels é a escala fixa de 4 níveis da pergunta de frustração.
func FrustrationLevels() []string { return []string{"nenhuma", "leve", "moderada", "alta"} }

var actionDescriptions = map[string]string{
	ActionAnswerField: "O usuário está respondendo à pergunta atual ou informando dados do formulário.",
	ActionDoubt:       "O usuário está fazendo uma pergunta ou tirando uma dúvida.",
	ActionFixField:    "O usuário quer corrigir um dado já informado.",
	ActionCancel:      "O usuário quer cancelar ou desistir do atendimento.",
	ActionHuman:       "O usuário quer falar com uma pessoa.",
	ActionOutOfScope:  "A mensagem não tem relação com o atendimento.",
	ActionOpenTask:    "O usuário pede uma tarefa aberta que não cabe nas demais opções.",
}

// RoleOf devolve o papel que responde a pergunta de chave key.
func RoleOf(key string) Role {
	switch {
	case len(key) > len(PrefixExtract) && key[:len(PrefixExtract)] == PrefixExtract:
		return RoleExtractor
	case key == QPreservesFacts || (len(key) > len(PrefixVerify) && key[:len(PrefixVerify)] == PrefixVerify):
		return RoleVerifier
	}
	return RoleRouter
}

// SplitByRole separa um mapa de perguntas por papel.
func SplitByRole(qs map[string]Question) map[Role]map[string]Question {
	out := map[Role]map[string]Question{}
	for k, q := range qs {
		r := RoleOf(k)
		if out[r] == nil {
			out[r] = map[string]Question{}
		}
		out[r][k] = q
	}
	return out
}

// Allowlist devolve as ações permitidas no estado (seção 12.8). openTask indica
// que o goal permite a ação tarefa_aberta.
func Allowlist(state domain.State, openTask bool) []string {
	if state == domain.StateConfirming {
		return []string{ActionDoubt, ActionFixField, ActionCancel, ActionHuman, ActionOutOfScope}
	}
	out := []string{ActionAnswerField, ActionDoubt, ActionFixField, ActionCancel, ActionHuman, ActionOutOfScope}
	if openTask {
		out = append(out, ActionOpenTask)
	}
	return out
}

// TurnConfig configura TurnQuestions.
type TurnConfig struct {
	openTask   bool
	frustation bool
	exact      bool
}

// QuestionOption configura TurnQuestions.
type QuestionOption func(*TurnConfig)

// WithOpenTask inclui a ação tarefa_aberta na allowlist.
func WithOpenTask(v bool) QuestionOption { return func(c *TurnConfig) { c.openTask = v } }

// WithoutFrustration omite a pergunta de frustração.
func WithoutFrustration() QuestionOption { return func(c *TurnConfig) { c.frustation = false } }

// WithExactValue inclui a pergunta mensagem_e_o_valor (política ByDecision).
func WithExactValue() QuestionOption { return func(c *TurnConfig) { c.exact = true } }

// TurnQuestions monta as perguntas do turno a partir do form, da sessão e da
// allowlist do estado atual. Nada é escrito à mão por mensagem. Os papéis das
// chaves são dados por RoleOf; separe-as com SplitByRole.
func TurnQuestions(f FormSpec, s domain.Session, opts ...QuestionOption) map[string]Question {
	cfg := TurnConfig{frustation: true}
	for _, o := range opts {
		o(&cfg)
	}
	fields := f.DecisionFields()
	qs := map[string]Question{}

	var actions []Option
	for _, a := range Allowlist(s.State, cfg.openTask) {
		actions = append(actions, Option{ID: a, Description: actionDescriptions[a]})
	}
	qs[QRoute] = Question{Kind: KindChoice, Instructions: "Qual é a intenção da última mensagem do usuário, considerando a pergunta atual do atendimento?", Options: actions}

	var current *FieldSpec
	var filled []Option
	for i := range fields {
		fs := fields[i]
		if fs.Name == s.CurrentField {
			current = &fields[i]
		}
		if s.IsFilled(fs.Name) {
			filled = append(filled, Option{ID: fs.Name, Description: fs.Describe})
		}
	}
	if s.State == domain.StateCollecting && current != nil {
		qs[QHasValue] = Question{Kind: KindNoul, Instructions: "A mensagem do usuário contém o valor pedido: " + current.Describe + "?"}
		if cfg.exact {
			qs[QExactValue] = Question{Kind: KindNoul, Instructions: "A mensagem do usuário é exatamente o valor pedido (" + current.Describe + "), sem nenhum texto a mais?"}
		}
	}
	if len(filled) > 0 {
		qs[QFieldToFix] = Question{Kind: KindChoice, Instructions: "Qual dado já informado o usuário quer corrigir?", Options: filled}
	}
	if cfg.frustation {
		qs[QFrustration] = Question{Kind: KindScore, Instructions: "Quão frustrado, irritado ou impaciente o usuário parece na conversa?", Levels: FrustrationLevels()}
	}
	if s.State == domain.StateCollecting {
		for _, fs := range fields {
			if s.IsFilled(fs.Name) {
				continue
			}
			qs[PrefixExtract+fs.Name] = ExtractQuestion(fs)
		}
	}
	return qs
}

// ExtractQuestion monta a pergunta extrai_{campo}. Campos de opções fechadas
// viram um Choice.
func ExtractQuestion(fs FieldSpec) Question {
	if len(fs.Options) > 0 {
		return Question{Kind: KindChoice, Instructions: "Qual opção o usuário escolheu para: " + fs.Describe + "? Considere só o que a mensagem afirma.", Options: fs.Options}
	}
	spec := fs.Extract
	return Question{Kind: KindExtract, Instructions: "Extraia da mensagem do usuário: " + fs.Describe + ". Se a mensagem não trouxer esse dado, não devolva valor.", Extract: &spec}
}

// VerifyQuestion monta a pergunta confirma_{campo} do verificador.
func VerifyQuestion(fs FieldSpec, value string) Question {
	return Question{Kind: KindNoul, Instructions: "O usuário afirmou, nesta conversa, que " + fs.Describe + " é \"" + value + "\"?"}
}
