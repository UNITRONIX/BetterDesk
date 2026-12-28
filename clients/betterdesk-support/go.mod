module github.com/unitronix/betterdesk-support

go 1.26.0

// SECURITY: mirrors the pin in betterdesk-server/go.mod. go1.26.4 ships the
// net/http advisories GO-2026-6603/6611/6612/6613/6617/6859/7052, all fixed by
// go1.26.12. Keep this line in step with the server module.
toolchain go1.26.12

require github.com/unitronix/betterdesk-server v0.0.0

require (
	github.com/coder/websocket v1.8.15 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	google.golang.org/protobuf v1.36.11 // indirect
)

replace github.com/unitronix/betterdesk-server => ../../betterdesk-server
