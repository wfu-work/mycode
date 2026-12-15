module mycode-plugin-mobile-sync

go 1.26.0

require (
	github.com/hashicorp/yamux v0.1.2
	github.com/wfu/mycode/sdk/plugin-go v0.0.0
	github.com/wfu/mycode/sdk/relayclient v0.0.0
	golang.org/x/net v0.65.0
)

replace (
	github.com/wfu/mycode/sdk/plugin-go => ../../sdk/plugin-go
	github.com/wfu/mycode/sdk/relayclient => ../../sdk/relayclient
)
