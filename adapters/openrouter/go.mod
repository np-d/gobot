module github.com/np-d/gobotlib/adapters/openrouter

go 1.27.1

require (
	github.com/OpenRouterTeam/go-sdk v0.9.254
	github.com/np-d/gobotlib v0.0.0
)

require github.com/spyzhov/ajson v0.9.6 // indirect

replace github.com/np-d/gobotlib => ../..
