module github.com/ngnl47/txbot

go 1.27.0

replace github.com/ngnl47/tx => ../tx

require (
	github.com/HdrHistogram/hdrhistogram-go v1.1.2
	github.com/dobyte/due/crypto/rsa/v2 v2.6.8
	github.com/dobyte/due/network/kcp/v2 v2.6.8
	github.com/dobyte/due/network/ws/v2 v2.6.8
	github.com/dobyte/due/v2 v2.6.8
	github.com/gorilla/websocket v1.5.3
	github.com/ngnl47/tx v0.0.0
	golang.org/x/sys v0.45.0
)

require (
	dario.cat/mergo v1.0.2 // indirect
	github.com/BurntSushi/toml v1.6.0 // indirect
	github.com/bytedance/gopkg v0.1.3 // indirect
	github.com/bytedance/sonic v1.15.5 // indirect
	github.com/bytedance/sonic/loader v0.5.3 // indirect
	github.com/clipperhouse/uax29/v2 v2.2.0 // indirect
	github.com/cloudwego/base64x v0.1.6 // indirect
	github.com/fsnotify/fsnotify v1.10.1 // indirect
	github.com/jinzhu/copier v0.4.0 // indirect
	github.com/klauspost/cpuid/v2 v2.2.9 // indirect
	github.com/klauspost/reedsolomon v1.12.4 // indirect
	github.com/mattn/go-runewidth v0.0.30 // indirect
	github.com/panjf2000/ants/v2 v2.12.1 // indirect
	github.com/pires/go-proxyproto v0.15.0 // indirect
	github.com/pkg/errors v0.9.1 // indirect
	github.com/shamaton/msgpack/v2 v2.4.1 // indirect
	github.com/tjfoc/gmsm v1.4.1 // indirect
	github.com/twitchyliquid64/golang-asm v0.15.1 // indirect
	github.com/xtaci/kcp-go/v5 v5.6.72 // indirect
	golang.org/x/arch v0.11.0 // indirect
	golang.org/x/crypto v0.51.0 // indirect
	golang.org/x/net v0.55.0 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/time v0.14.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/dobyte/due/v2 => ../due-for-tx

replace github.com/dobyte/due/network/ws/v2 => ../due-for-tx/network/ws

replace github.com/dobyte/due/network/kcp/v2 => ../due-for-tx/network/kcp

replace github.com/dobyte/due/crypto/rsa/v2 => ../due-for-tx/crypto/rsa
