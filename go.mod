module github.com/eomecon/silphium

go 1.27

require (
	github.com/eomecon/heron v0.0.1
	github.com/surrealdb/surrealdb.go/v2 v2.0.1
)

// heron v0.0.1 already carries Mode/Confirm, so no local replace is needed.
// When heron changes during silphium work, add a temporary
// `replace github.com/eomecon/heron => ../heron` locally and never commit it.

require (
	github.com/bytedance/gopkg v0.1.3 // indirect
	github.com/bytedance/sonic v1.15.5 // indirect
	github.com/bytedance/sonic/loader v0.5.3 // indirect
	github.com/cloudwego/base64x v0.1.6 // indirect
	github.com/fxamacker/cbor/v2 v2.9.2 // indirect
	github.com/gofrs/uuid v4.4.0+incompatible // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/klauspost/cpuid/v2 v2.2.9 // indirect
	github.com/twitchyliquid64/golang-asm v0.15.1 // indirect
	github.com/x448/float16 v0.8.4 // indirect
	golang.org/x/arch v0.0.0-20210923205945-b76863e36670 // indirect
	golang.org/x/sys v0.22.0 // indirect
)
