module mycode-plugin-mobile-sync

go 1.26.0

require (
	github.com/hashicorp/yamux v0.1.2
	github.com/ncruces/go-sqlite3 v0.39.0
	github.com/wfu/mycode/sdk/mobilepush v0.0.0
	github.com/wfu/mycode/sdk/plugin-go v0.0.0
	github.com/wfu/mycode/sdk/relayclient v0.0.0
	golang.org/x/net v0.65.0
)

require (
	github.com/ncruces/go-sqlite3-wasm/v6 v6.8.35500 // indirect
	github.com/ncruces/julianday v1.0.0 // indirect
	github.com/wfu-work/mypush-sdk/go v0.4.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
)

replace (
	github.com/wfu/mycode/sdk/mobilepush => ../../sdk/mobilepush
	github.com/wfu/mycode/sdk/plugin-go => ../../sdk/plugin-go
	github.com/wfu/mycode/sdk/relayclient => ../../sdk/relayclient
)
