package clientpanel

import (
	"io/fs"
)

func readAsset(name string) ([]byte, error) {
	return fs.ReadFile(assetFS(), name)
}
