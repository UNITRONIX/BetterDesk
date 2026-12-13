package db

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"testing"
)

func TestPeerUUIDBase64MatchesDashedWire(t *testing.T) {
	const dashed = "84604a69-cb43-4523-b568-902d08eaa38c"
	encoded := base64.StdEncoding.EncodeToString([]byte(dashed))
	if encoded != "ODQ2MDRhNjktY2I0My00NTIzLWI1NjgtOTAyZDA4ZWFhMzhj" {
		t.Fatalf("fixture base64 = %s", encoded)
	}
	wire := []byte(dashed)
	storedHex := hex.EncodeToString(wire)

	if !SameDeviceUUID(encoded, dashed) {
		t.Fatal("base64 enrollment UUID must match the dashed machine uid")
	}
	if !SameDeviceUUID(storedHex, dashed) {
		t.Fatal("signal hex UUID must match the dashed machine uid")
	}
	if !SameDeviceUUID(encoded, storedHex) {
		t.Fatal("base64 and signal hex of the same uid must match")
	}
	if got := NormalizeStoredPeerUUID(encoded); got != storedHex {
		t.Fatalf("storage form = %s, want %s", got, storedHex)
	}
	if got := NormalizeStoredPeerUUID(dashed); got != storedHex {
		t.Fatalf("dashed storage form = %s, want %s", got, storedHex)
	}
	if got := NormalizeStoredPeerUUID(storedHex); got != storedHex {
		t.Fatalf("canonical hex was rewritten: %s", got)
	}

	upper := "84604A69-CB43-4523-B568-902D08EAA38C"
	if !SameDeviceUUID(upper, dashed) {
		t.Fatal("UUID case must not split one machine")
	}
}

func TestPeerUUIDDifferentMachinesStayDistinct(t *testing.T) {
	const dashed = "84604a69-cb43-4523-b568-902d08eaa38c"
	other := "11111111-1111-4111-8111-111111111111"
	encoded := base64.StdEncoding.EncodeToString([]byte(dashed))
	if SameDeviceUUID(encoded, other) {
		t.Fatal("base64 of one machine matched a different UUID")
	}
	if SameDeviceUUID(dashed, other) {
		t.Fatal("distinct dashed UUIDs matched")
	}
	if SameDeviceUUID("same-machine-uuid", "different-machine") {
		t.Fatal("opaque machine uids matched")
	}
	if got := NormalizeStoredPeerUUID("same-machine-uuid"); got != "same-machine-uuid" {
		t.Fatalf("opaque uuid rewritten to %s", got)
	}
	// A short Base64 string is not a machine uid and must not be rewritten.
	if got := NormalizeStoredPeerUUID("YQ=="); got != "YQ==" {
		t.Fatalf("unrelated base64 rewritten to %s", got)
	}
}

func TestPeerUUIDLinuxMachineIDBase64(t *testing.T) {
	const machineID = "0123456789abcdef0123456789abcdef"
	encoded := base64.StdEncoding.EncodeToString([]byte(machineID))
	if !SameDeviceUUID(encoded, machineID) {
		t.Fatal("base64 machine-id must match the hex machine-id")
	}
	if got := NormalizeStoredPeerUUID(encoded); got != machineID {
		t.Fatalf("machine-id storage = %s, want %s", got, machineID)
	}
	if got := NormalizeStoredPeerUUID(machineID); got != machineID {
		t.Fatalf("machine-id hex rewritten to %s", got)
	}
	wire := CanonicalPeerUUIDBytes([]byte(machineID))
	stored := PeerUUIDIdentity(encoded)
	if !bytes.Equal(wire, stored) || len(wire) != 16 {
		t.Fatalf("machine-id identity = %x vs %x", wire, stored)
	}
}

func TestPeerUUIDLegacyHexAndBinary(t *testing.T) {
	const hexUUID = "fe81664074fd4162aede9234abae6a78"
	binary := PeerUUIDIdentity(hexUUID)
	if len(binary) != 16 || hex.EncodeToString(binary) != hexUUID {
		t.Fatalf("identity = %x", binary)
	}
	if !bytes.Equal(binary, CanonicalPeerUUIDBytes([]byte(hexUUID))) {
		t.Fatal("ASCII hex wire form must match the 16-byte identity")
	}
	// 16 opaque bytes are kept even when they are printable.
	opaque := []byte("persisted-uuid-1")
	if got := CanonicalPeerUUIDBytes(opaque); !bytes.Equal(got, opaque) {
		t.Fatalf("opaque 16-byte uid changed: %q", got)
	}
	if got := NormalizeStoredPeerUUID("persisted-uuid-1"); got != "persisted-uuid-1" {
		t.Fatalf("opaque text rewritten to %s", got)
	}
}

func TestMigratePeerUUIDEncoding(t *testing.T) {
	database := newTestDB(t)
	const dashed = "84604a69-cb43-4523-b568-902d08eaa38c"
	encoded := base64.StdEncoding.EncodeToString([]byte(dashed))
	want := hex.EncodeToString([]byte(dashed))
	if err := database.UpsertPeer(&Peer{ID: "WIN484", UUID: encoded, Status: "OFFLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertPeer(&Peer{ID: "OPAQUE1", UUID: "same-machine-uuid", Status: "OFFLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}

	peer, err := database.GetPeer("WIN484")
	if err != nil || peer == nil {
		t.Fatalf("GetPeer: %v %+v", err, peer)
	}
	if peer.UUID != want {
		t.Fatalf("migrated uuid = %s, want %s", peer.UUID, want)
	}
	opaque, err := database.GetPeer("OPAQUE1")
	if err != nil || opaque == nil || opaque.UUID != "same-machine-uuid" {
		t.Fatalf("opaque uuid changed: %+v %v", opaque, err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	peer, err = database.GetPeer("WIN484")
	if err != nil || peer == nil || peer.UUID != want {
		t.Fatalf("second migrate changed uuid: %+v %v", peer, err)
	}
}
