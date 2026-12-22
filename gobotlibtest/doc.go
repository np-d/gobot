// Package gobotlibtest é o kit de testes da lib: fakes em memória, seguros para
// concorrência, de todas as portas; fakes roteirizados de DecisionModel e de
// llm.Model; um relógio controlável; o harness de conversa para a aplicação
// testar os próprios fluxos sem infraestrutura; e as suítes de contrato
// Run{Porta}Contract, que os adaptadores rodam contra a própria implementação.
//
// Nenhum fake usa o relógio real nem aleatoriedade.
package gobotlibtest
