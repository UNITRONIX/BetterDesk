package plugins

// Safe file references: a plugin manifest names files inside its own directory
// and the asset route maps a URL path onto the same directory. Both go through
// SafeRelPath/SafeJoin so a reference can never leave the plugin directory.

import (
	"errors"
	"path"
	"path/filepath"
	"strings"
)

// SafeRelPath reports whether ref is a clean relative slash path without
// traversal segments, drive letters or backslashes.
func SafeRelPath(ref string) bool {
	if ref == "" || len(ref) > 255 {
		return false
	}
	if strings.ContainsAny(ref, "\\:\x00") {
		return false
	}
	if strings.HasPrefix(ref, "/") {
		return false
	}
	if path.Clean(ref) != ref || path.Clean(ref) == "." {
		return false
	}
	for _, seg := range strings.Split(ref, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// SafeJoin resolves ref under dir, refusing anything SafeRelPath rejects and
// any result that would land outside dir.
func SafeJoin(dir, ref string) (string, error) {
	if !SafeRelPath(ref) {
		return "", errors.New("unsafe path")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	full := filepath.Join(root, filepath.FromSlash(ref))
	rel, err := filepath.Rel(root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes plugin directory")
	}
	return full, nil
}
