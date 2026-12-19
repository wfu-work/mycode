module mycode

go 1.27.3

require (
	github.com/egoist/mygo v1.0.0-beta.12
	github.com/hashicorp/yamux v0.1.2
	github.com/ncruces/go-sqlite3 v0.39.0
	github.com/tetratelabs/wazero v1.12.0
	github.com/wfu/mycode/sdk/mobilepush v0.0.0
	github.com/wfu/mycode/sdk/plugin-go v0.0.0
	github.com/wfu/mycode/sdk/relayclient v0.0.0
	golang.org/x/image v0.49.0
	golang.org/x/net v0.65.0
	golang.org/x/sys v0.51.0
	golang.org/x/text v0.45.0
)

replace (
	github.com/wfu/mycode/sdk/mobilepush => ./sdk/mobilepush
	github.com/wfu/mycode/sdk/plugin-go => ./sdk/plugin-go
	github.com/wfu/mycode/sdk/relayclient => ./sdk/relayclient
)

require (
	github.com/cloudflare/circl v1.6.5 // indirect
	github.com/ebitengine/purego v0.11.3 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/ncruces/go-sqlite3-wasm/v6 v6.8.35500 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	github.com/wfu-work/mypush-sdk/go v0.4.0 // indirect
	golang.org/x/crypto v0.61.0 // indirect
)
