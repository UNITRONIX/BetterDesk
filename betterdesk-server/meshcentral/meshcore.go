package meshcentral

import (
	"crypto/sha512"
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// sumAllocation adds base and extra when the sum fits in an int.
// The bounds check sits in the same function as the addition so a wrapped
// size cannot reach make or strings.Builder.Grow (CodeQL go/allocation-size-overflow).
func sumAllocation(base, extra int) (int, bool) {
	if base < 0 || extra < 0 || base > math.MaxInt-extra {
		return 0, false
	}
	return base + extra, true
}

//go:embed assets/bettercore.js assets/modules_meshcore/win-terminal.js
var embeddedAssets embed.FS

// CoreAssets holds BetterCore (AGPL) pushed to MeshAgent after handshake.
type CoreAssets struct {
	CoreModule        []byte // JavaScript served by /bettercore.js (includes addModule preamble)
	CoreModulePayload []byte // four-byte module prefix followed by JavaScript
	CoreModuleHash    []byte // SHA-384 of CoreModulePayload
	Version           string
}

// LoadCoreAssets reads meshcore from disk override or embedded bundle.
// When assetsDir contains bettercore.js it is used as the main core script;
// win-terminal.js is loaded from assetsDir/modules_meshcore/ when present,
// otherwise from the embedded Apache-2.0 module (MeshCentral parity).
func LoadCoreAssets(version string, assetsDir string) (*CoreAssets, error) {
	corePath := filepath.Join(assetsDir, "bettercore.js")
	core, err := readAsset(corePath, "assets/bettercore.js")
	if err != nil {
		return nil, fmt.Errorf("meshcore: %w", err)
	}
	winTermPath := filepath.Join(assetsDir, "modules_meshcore", "win-terminal.js")
	winTerm, err := readAsset(winTermPath, "assets/modules_meshcore/win-terminal.js")
	if err != nil {
		return nil, fmt.Errorf("meshcore win-terminal: %w", err)
	}
	script, err := buildCoreScript(core, winTerm)
	if err != nil {
		return nil, err
	}
	payloadLen, ok := sumAllocation(4, len(script))
	if !ok {
		return nil, fmt.Errorf("meshcore: core script exceeds maximum size")
	}
	payload := make([]byte, payloadLen)
	copy(payload[4:], script)
	h := sha512.Sum384(payload)
	return &CoreAssets{
		CoreModule:        script,
		CoreModulePayload: payload,
		CoreModuleHash:    h[:],
		Version:           version,
	}, nil
}

// buildCoreScript prepends MeshCentral-style addModule("win-terminal", …) so
// stock MeshAgent can require('win-terminal') for Windows terminals.
func buildCoreScript(bettercore, winTerminal []byte) ([]byte, error) {
	quoted, err := json.Marshal(string(winTerminal))
	if err != nil {
		return nil, fmt.Errorf("meshcore: encode win-terminal: %w", err)
	}
	var b strings.Builder
	header, ok := sumAllocation(len(quoted), 128)
	if !ok {
		return nil, fmt.Errorf("meshcore: core script exceeds maximum size")
	}
	grow, ok := sumAllocation(header, len(bettercore))
	if !ok {
		return nil, fmt.Errorf("meshcore: core script exceeds maximum size")
	}
	b.Grow(grow)
	b.WriteString("try { addModule(\"win-terminal\", ")
	b.Write(quoted)
	b.WriteString("); } catch (ex) { }\r\n")
	b.Write(bettercore)
	return []byte(b.String()), nil
}

func readAsset(path, embedName string) ([]byte, error) {
	if path != "" {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return embeddedAssets.ReadFile(embedName)
}

// BuildCoreModulePacket returns a MeshCommand_CoreModule packet.
func BuildCoreModulePacket(hash, payload []byte) []byte {
	if len(hash) != sha384Size || len(payload) < 4 {
		return nil
	}
	pktLen, ok := sumAllocation(4+sha384Size, len(payload))
	if !ok {
		return nil
	}
	pkt := make([]byte, pktLen)
	binaryPutU16(pkt, 0, cmdCoreModule)
	binaryPutU16(pkt, 2, 0)
	copy(pkt[4:4+len(hash)], hash)
	copy(pkt[4+len(hash):], payload)
	return pkt
}

// BuildCoreOkPacket returns cmd 16 (core approved).
func BuildCoreOkPacket() []byte {
	p := make([]byte, 2)
	binaryPutU16(p, 0, cmdCoreOk)
	return p
}

// BuildCoreModuleHashRequest requests agent core hash (cmd 11).
func BuildCoreModuleHashRequest() []byte {
	p := make([]byte, 4)
	binaryPutU16(p, 0, cmdCoreModuleHash)
	binaryPutU16(p, 2, 0)
	return p
}

func binaryPutU16(b []byte, off int, v uint16) {
	b[off] = byte(v >> 8)
	b[off+1] = byte(v)
}
