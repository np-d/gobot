module github.com/np-d/gobotlib/adapters/redis

go 1.27.1

require (
	github.com/alicebob/miniredis/v2 v2.41.0
	github.com/np-d/gobotlib v0.0.0
	github.com/redis/go-redis/v9 v9.24.1
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/yuin/gopher-lua v1.1.1 // indirect
	go.uber.org/atomic v1.12.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/np-d/gobotlib => ../..
