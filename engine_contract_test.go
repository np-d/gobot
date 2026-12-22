package gobotlib_test

import (
	"testing"

	"github.com/np-d/gobotlib/engine"
	"github.com/np-d/gobotlib/engine/agent"
	"github.com/np-d/gobotlib/engine/guided"
	"github.com/np-d/gobotlib/engine/hybrid"
	"github.com/np-d/gobotlib/engine/programmed"
	"github.com/np-d/gobotlib/gobotlibtest"
)

func TestEngineContractAllEngines(t *testing.T) {
	engines := map[string]func() engine.Engine{
		"programmed": func() engine.Engine { return programmed.New() },
		"guided":     func() engine.Engine { return guided.New() },
		"agent":      func() engine.Engine { return agent.New() },
		"hybrid": func() engine.Engine {
			return hybrid.New(programmed.New(), guided.New(), hybrid.WithPolicy(hybrid.PerFlow(map[string]hybrid.Route{"cadastro": hybrid.Interpreted})))
		},
	}
	for name, mk := range engines {
		t.Run(name, func(t *testing.T) { gobotlibtest.RunEngineContract(t, mk) })
	}
}
