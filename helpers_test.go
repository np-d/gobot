package gobotlib_test

import (
	"context"
	"sync"
	"testing"

	"github.com/np-d/gobotlib"
	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/flow"
	"github.com/np-d/gobotlib/form"
	"github.com/np-d/gobotlib/gobotlibtest"
)

type Cadastro = gobotlibtest.Cadastro

func cadastroForm() *form.Definition[Cadastro] { return gobotlibtest.CadastroForm() }

func cadastroFlow(t testing.TB, opts ...flow.Option) flow.Flow {
	return gobotlibtest.CadastroFlow(t, opts...)
}

func setCatalog(k *gobotlibtest.Kit) { k.UseCadastroCatalog() }

func newBot(t testing.TB, k *gobotlibtest.Kit, eng engine.Engine, extra ...gobotlib.Option) *gobotlib.Bot {
	t.Helper()
	setCatalog(k)
	opts := append(k.Options(), gobotlib.WithFlows(cadastroFlow(t)))
	if eng != nil {
		opts = append(opts, gobotlib.WithEngine(eng))
	}
	bot, err := gobotlib.New(k.Sessions, append(opts, extra...)...)
	if err != nil {
		t.Fatal(err)
	}
	return bot
}

func newHarness(t *testing.T, eng engine.Engine, extra ...gobotlib.Option) (*gobotlibtest.Harness, *gobotlibtest.Kit) {
	t.Helper()
	k := gobotlibtest.NewKit()
	bot := newBot(t, k, eng, extra...)
	h := gobotlibtest.NewHarness(t, bot, gobotlibtest.WithKit(k), gobotlibtest.WithFlows(cadastroFlow(t)))
	botsMu.Lock()
	bots[h] = bot
	botsMu.Unlock()
	return h, k
}

var bots = map[*gobotlibtest.Harness]*gobotlib.Bot{}
var botsMu sync.Mutex

func botOf(h *gobotlibtest.Harness) *gobotlib.Bot {
	botsMu.Lock()
	defer botsMu.Unlock()
	return bots[h]
}

// fill preenche o form inteiro pelo caminho programado e devolve o turno do resumo.
func fill(h *gobotlibtest.Harness) *gobotlibtest.Turn {
	h.User("oi")
	h.User("Maria Silva")
	h.User("maria@ex.com")
	return h.User("Campinas")
}

var _ = context.Background
