//go:build windows

package main

import (
	"fmt"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func dialTestPipe(name string) (windows.Handle, error) {
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(ptr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, nil, windows.OPEN_EXISTING,
		windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IMPERSONATION, 0)
}

func currentUserSID(t *testing.T) string {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	sid, err := tokenUserSID(token)
	if err != nil {
		t.Fatal(err)
	}
	return sid
}

func TestWindowsPipePeerTrustPinsServiceSID(t *testing.T) {
	sid := currentUserSID(t)
	name := fmt.Sprintf(`\\.\pipe\betterdesk-hostd-test-%d-%d`, windows.GetCurrentProcessId(), time.Now().UnixNano())
	cfg := &Config{ServiceUser: "test", ServiceUserSID: sid, AllowRestart: []string{"betterdesk-server"}}
	ln, err := listenOn(name, cfg)
	if err != nil {
		t.Fatalf("listenOn: %v", err)
	}
	defer ln.Close()

	accepted := make(chan *pipeConn, 1)
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			accepted <- conn.(*pipeConn)
		}
	}()

	var client windows.Handle
	deadline := time.Now().Add(5 * time.Second)
	for {
		client, err = dialTestPipe(name)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dial pipe: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	defer windows.CloseHandle(client)

	var server *pipeConn
	select {
	case server = <-accepted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for pipe accept")
	}
	defer server.Close()

	if rid, ok := peerTrusted(server, cfg); !ok || rid <= 0 {
		t.Fatalf("own service SID rejected: rid=%d ok=%v", rid, ok)
	}
	wrong := &Config{ServiceUser: "other", ServiceUserSID: "S-1-5-21-1-2-3-500", AllowRestart: []string{"betterdesk-server"}}
	if _, ok := peerTrusted(server, wrong); ok {
		t.Fatal("mismatched service SID accepted")
	}
}
