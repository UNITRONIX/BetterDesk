module github.com/unitronix/betterdesk-support

go 1.26.0

require github.com/unitronix/betterdesk-server v0.0.0

require (
	github.com/coder/websocket v1.8.15 // indirect
	golang.org/x/crypto v0.62.0 // indirect
	golang.org/x/sys v0.51.0 // indirect
	google.golang.org/protobuf v1.36.11 // indirect
)

replace github.com/unitronix/betterdesk-server => ../../betterdesk-server
