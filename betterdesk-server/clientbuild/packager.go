package clientbuild

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

//go:embed scripts/setup.ps1
var setupPs1Script []byte

//go:embed scripts/setup.sh
var setupShScript []byte

const (
	packageName       = "betterdesk-helpdesk"
	packageTitle      = "BetterDesk Helpdesk Client"
	packageMaintainer = "BetterDesk <support@betterdesk.local>"
	packageURL        = "https://betterdesk.eu"
	packageLicense    = "AGPL-3.0"

	// msiUpgradeCode is fixed so rebuilt MSI packages upgrade in place.
	msiUpgradeCode = "{7A9C4E21-5B8D-4F3A-9E62-1C4D8B0A7F53}"

	packageVersionPattern = `^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`

	maxTarEntryBytes = 1 << 30
)

// Package failure codes; the Node panel renders matching messages.
const (
	PackageFailureBaseMissing      = "base_missing"
	PackageFailureToolchainMissing = "toolchain_missing"
	PackageFailureBuildFailed      = "build_failed"
)

// Request-level sentinel errors so API handlers can map build failures to
// distinct HTTP status codes without matching message text.
var (
	ErrInvalidRequest   = errors.New("clientbuild: invalid package request")
	ErrNoBaseReleases   = errors.New("clientbuild: no base releases cached")
	ErrBaseTagNotCached = errors.New("clientbuild: base release not cached")
)

var packageExtensions = map[string]string{
	"msi":      ".msi",
	"zip":      ".zip",
	"deb":      ".deb",
	"rpm":      ".rpm",
	"arch":     ".pkg.tar.zst",
	"portable": ".tar.gz",
}

var packageFormatsByOS = map[string]map[string]bool{
	"windows": {"msi": true, "zip": true},
	"linux":   {"deb": true, "rpm": true, "arch": true, "portable": true},
	"macos":   {"portable": true},
}

var packageArchs = map[string]bool{"x86_64": true, "aarch64": true}

var debArchitectures = map[string]string{"x86_64": "amd64", "aarch64": "arm64"}

// PackageTarget is one requested installer variant.
type PackageTarget struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Format string `json:"format"`
}

// PackageRequest describes the packages to assemble from a cached base release.
type PackageRequest struct {
	Version string          `json:"version"`
	Tag     string          `json:"tag,omitempty"`
	Targets []PackageTarget `json:"targets"`
	Config  ConfigRequest   `json:"config"`
}

// PackageArtifact is one assembled package plus its store registration.
type PackageArtifact struct {
	Target       PackageTarget `json:"target"`
	Version      string        `json:"version"`
	Path         string        `json:"path"`
	SHA256       string        `json:"sha256"`
	Size         int64         `json:"size"`
	GUID         string        `json:"guid"`
	DownloadPath string        `json:"download_path,omitempty"`
}

// PackageFailure records why one target could not be assembled.
type PackageFailure struct {
	Target PackageTarget `json:"target"`
	Code   string        `json:"code"`
	Error  string        `json:"error"`
}

// PackageResult aggregates per-target outcomes; a top-level error is reserved
// for request-level problems (bad input, no cached base, config failure).
type PackageResult struct {
	Version   string            `json:"version"`
	Tag       string            `json:"tag"`
	Artifacts []PackageArtifact `json:"artifacts"`
	Failures  []PackageFailure  `json:"failures,omitempty"`
}

var packageVersionRegexp = regexp.MustCompile(packageVersionPattern)

// BuildPackages assembles helpdesk installer packages from cached base
// binaries. Every bundle carries the signed connection config plus the
// platform setup helper; the plaintext config is relocated into the client
// secret store by the helper (or by the client on first run) and removed.
func (m *Manager) BuildPackages(ctx context.Context, req PackageRequest) (*PackageResult, error) {
	if err := validatePackageRequest(req); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	tag, err := m.resolveBaseTag(strings.TrimSpace(req.Tag))
	if err != nil {
		return nil, err
	}
	baseBuilds, err := m.baseBuildsByTarget(tag)
	if err != nil {
		return nil, err
	}
	signed, err := m.GenerateClientConfig(req.Config)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRequest, err)
	}
	fingerprint, err := configFingerprint(signed.Config)
	if err != nil {
		return nil, err
	}

	version := strings.TrimSpace(req.Version)
	res := &PackageResult{Version: version, Tag: tag}
	for _, target := range req.Targets {
		artifact, failure := m.buildPackageTarget(ctx, target, version, tag, baseBuilds, signed, fingerprint)
		if failure != nil {
			res.Failures = append(res.Failures, *failure)
			continue
		}
		res.Artifacts = append(res.Artifacts, *artifact)
	}
	return res, nil
}

func validatePackageRequest(req PackageRequest) error {
	version := strings.TrimSpace(req.Version)
	if !packageVersionRegexp.MatchString(version) {
		return fmt.Errorf("clientbuild: package version %q is invalid", req.Version)
	}
	if len(req.Targets) == 0 {
		return errors.New("clientbuild: at least one package target is required")
	}
	if len(req.Targets) > 32 {
		return errors.New("clientbuild: too many package targets (max 32)")
	}
	seen := make(map[PackageTarget]bool, len(req.Targets))
	for _, target := range req.Targets {
		if !packageArchs[target.Arch] {
			return fmt.Errorf("clientbuild: unsupported arch %q", target.Arch)
		}
		if !packageFormatsByOS[target.OS][target.Format] {
			return fmt.Errorf("clientbuild: unsupported target %s/%s/%s", target.OS, target.Arch, target.Format)
		}
		if seen[target] {
			return fmt.Errorf("clientbuild: duplicate target %s/%s/%s", target.OS, target.Arch, target.Format)
		}
		seen[target] = true
	}
	return nil
}

// resolveBaseTag picks the requested cached base tag or the highest cached one.
func (m *Manager) resolveBaseTag(requested string) (string, error) {
	builds, err := m.opts.Store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindBase})
	if err != nil {
		return "", err
	}
	if len(builds) == 0 {
		return "", fmt.Errorf("%w; sync a release first", ErrNoBaseReleases)
	}
	tags := make([]string, 0, len(builds))
	seen := map[string]bool{}
	for _, b := range builds {
		if !seen[b.Tag] {
			seen[b.Tag] = true
			tags = append(tags, b.Tag)
		}
	}
	if requested != "" {
		if !seen[requested] {
			return "", fmt.Errorf("%w: base release %s; sync it first", ErrBaseTagNotCached, requested)
		}
		return requested, nil
	}
	sort.Slice(tags, func(i, j int) bool { return compareTags(tags[i], tags[j]) < 0 })
	return tags[len(tags)-1], nil
}

func (m *Manager) baseBuildsByTarget(tag string) (map[string]*db.ClientBuild, error) {
	builds, err := m.opts.Store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindBase, Tag: tag})
	if err != nil {
		return nil, err
	}
	out := make(map[string]*db.ClientBuild, len(builds))
	for _, b := range builds {
		out[b.OS+"/"+b.Arch+"/"+b.Format] = b
	}
	return out, nil
}

// compareTags orders stable release tags ("v1.2.10" > "v1.2.3").
func compareTags(a, b string) int {
	pa := strings.Split(strings.TrimPrefix(a, "v"), ".")
	pb := strings.Split(strings.TrimPrefix(b, "v"), ".")
	n := len(pa)
	if len(pb) > n {
		n = len(pb)
	}
	for i := 0; i < n; i++ {
		var ai, bi int
		if i < len(pa) {
			ai, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			bi, _ = strconv.Atoi(pb[i])
		}
		if ai != bi {
			if ai < bi {
				return -1
			}
			return 1
		}
	}
	return 0
}

// configFingerprint hashes the connection contract without the generation
// timestamp so an unchanged config keeps its package cache across rebuilds.
func configFingerprint(cfg ClientConnectionConfig) (string, error) {
	cfg.GeneratedAt = ""
	canonical, err := canonicalJSON(cfg)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])[:16], nil
}

func (m *Manager) buildPackageTarget(ctx context.Context, target PackageTarget, version, tag string,
	baseBuilds map[string]*db.ClientBuild, signed *SignedClientConfig, fingerprint string,
) (*PackageArtifact, *PackageFailure) {
	fail := func(code string, err error) (*PackageArtifact, *PackageFailure) {
		return nil, &PackageFailure{Target: target, Code: code, Error: err.Error()}
	}

	// Every installer is assembled from the portable base tree of the same
	// OS/arch; installers and DMGs cannot be unpacked without executing them.
	baseKey := target.OS + "/" + target.Arch + "/portable"
	base, ok := baseBuilds[baseKey]
	if !ok {
		return fail(PackageFailureBaseMissing,
			fmt.Errorf("no cached portable base binary for %s/%s", target.OS, target.Arch))
	}
	if _, err := os.Stat(base.Path); err != nil {
		return fail(PackageFailureBaseMissing,
			fmt.Errorf("base binary is no longer on disk: %s", base.Path))
	}

	ext := packageExtensions[target.Format]
	artifactName := fmt.Sprintf("BetterDesk_Helpdesk_%s_%s_%s_%s%s", version, target.OS, target.Arch, target.Format, ext)
	cacheDir := filepath.Join(m.PackagesDir(), fingerprint, version,
		fmt.Sprintf("%s-%s-%s", target.OS, target.Arch, target.Format))
	artifactPath := filepath.Join(cacheDir, artifactName)

	// Reuse a cached artifact when the sidecar still matches the file bytes.
	if sha, _, err := hashFile(artifactPath); err == nil {
		if want, rerr := os.ReadFile(artifactPath + ".sha256"); rerr == nil &&
			strings.HasPrefix(strings.TrimSpace(string(want)), sha) {
			if artifact, rerr := m.registerPackageBuild(artifactPath, target, version, tag); rerr == nil {
				return artifact, nil
			} else {
				return fail(PackageFailureBuildFailed, rerr)
			}
		}
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return fail(PackageFailureBuildFailed, err)
	}
	stage := filepath.Join(cacheDir, ".stage")
	os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return fail(PackageFailureBuildFailed, err)
	}
	defer os.RemoveAll(stage)
	if err := extractTarGz(base.Path, stage); err != nil {
		return fail(PackageFailureBuildFailed, err)
	}

	helpdeskDir := filepath.Join(stage, "helpdesk")
	if err := os.MkdirAll(helpdeskDir, 0o755); err != nil {
		return fail(PackageFailureBuildFailed, err)
	}
	scriptName := "setup.sh"
	scriptBytes := setupShScript
	if target.OS == "windows" {
		scriptName = "setup.ps1"
		scriptBytes = setupPs1Script
	}
	if err := os.WriteFile(filepath.Join(helpdeskDir, scriptName), scriptBytes, 0o755); err != nil {
		return fail(PackageFailureBuildFailed, err)
	}
	if err := os.WriteFile(filepath.Join(helpdeskDir, "config.b64"), []byte(signed.Signed+"\n"), 0o644); err != nil {
		return fail(PackageFailureBuildFailed, err)
	}

	var buildErr error
	switch target.Format {
	case "msi":
		buildErr = m.buildMsi(ctx, stage, artifactPath, target, version)
	case "zip":
		buildErr = buildZipArchive(stage, artifactPath)
	case "deb":
		buildErr = m.buildDeb(ctx, stage, artifactPath, cacheDir, target, version)
	case "rpm":
		buildErr = m.buildRpm(ctx, stage, artifactPath, cacheDir, target, version)
	case "arch":
		buildErr = m.buildArch(ctx, stage, artifactPath, cacheDir, target, version)
	case "portable":
		buildErr = buildPortableTarGz(stage, artifactPath)
	}
	if buildErr != nil {
		code := PackageFailureBuildFailed
		if errors.Is(buildErr, ErrToolchainMissing) {
			code = PackageFailureToolchainMissing
		}
		_ = os.Remove(artifactPath)
		return fail(code, buildErr)
	}

	artifact, err := m.registerPackageBuild(artifactPath, target, version, tag)
	if err != nil {
		return fail(PackageFailureBuildFailed, err)
	}
	return artifact, nil
}

// registerPackageBuild hashes the artifact, writes the sidecar, registers the
// store row and copies the pair into the helpdesk download directory.
func (m *Manager) registerPackageBuild(artifactPath string, target PackageTarget, version, tag string) (*PackageArtifact, error) {
	sha, size, err := hashFile(artifactPath)
	if err != nil {
		return nil, err
	}
	sidecar := artifactPath + ".sha256"
	if err := os.WriteFile(sidecar, []byte(sha+"  "+filepath.Base(artifactPath)+"\n"), 0o644); err != nil {
		return nil, err
	}

	guid := ""
	existing, err := m.opts.Store.GetClientBuildByTarget(db.ClientBuildKindPackage, tag, version, target.OS, target.Arch, target.Format)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.Path == artifactPath && existing.SHA256 == sha {
		guid = existing.GUID
	} else {
		// A changed config produces a different artifact for the same target
		// key: revoke the stale ledger row before registering the new one.
		if existing != nil && existing.Status != db.ClientBuildStatusRevoked {
			if err := m.opts.Store.SetClientBuildStatus(existing.GUID, db.ClientBuildStatusRevoked); err != nil {
				return nil, err
			}
		}
		build := &db.ClientBuild{
			Kind:      db.ClientBuildKindPackage,
			Version:   version,
			Tag:       tag,
			OS:        target.OS,
			Arch:      target.Arch,
			Format:    target.Format,
			Path:      artifactPath,
			SHA256:    sha,
			SizeBytes: size,
			Status:    db.ClientBuildStatusCached,
		}
		if err := m.opts.Store.CreateClientBuild(build); err != nil {
			return nil, err
		}
		guid = build.GUID
	}

	downloadPath := ""
	if strings.TrimSpace(m.opts.DownloadDir) != "" {
		if err := os.MkdirAll(m.opts.DownloadDir, 0o755); err != nil {
			return nil, err
		}
		dst := filepath.Join(m.opts.DownloadDir, filepath.Base(artifactPath))
		if err := copyFile(artifactPath, dst); err != nil {
			return nil, err
		}
		downloadPath = dst
		if err := copyFile(sidecar, dst+".sha256"); err != nil {
			return nil, err
		}
	}
	return &PackageArtifact{
		Target:       target,
		Version:      version,
		Path:         artifactPath,
		SHA256:       sha,
		Size:         size,
		GUID:         guid,
		DownloadPath: downloadPath,
	}, nil
}

// ---------------------------------------------------------------------------
// Archive helpers
// ---------------------------------------------------------------------------

// extractTarGz unpacks a portable base archive into dest with tar-slip guards.
func extractTarGz(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("clientbuild: base archive is not gzip: %w", err)
	}
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("clientbuild: read base archive: %w", err)
		}
		clean := filepath.Clean(filepath.FromSlash(hdr.Name))
		// IsAbs alone misses slash-led names on Windows, so check separators too.
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "\\") ||
			clean == ".." || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
			return fmt.Errorf("clientbuild: unsafe path in base archive: %q", hdr.Name)
		}
		target := filepath.Join(dest, clean)
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := fs.FileMode(hdr.Mode).Perm()
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, io.LimitReader(tr, maxTarEntryBytes)); err != nil {
				out.Close()
				return err
			}
			out.Close()
		case tar.TypeSymlink:
			// Symlinks are a convenience for Linux bundles; skipping them keeps
			// packaging working on servers where symlink creation is restricted.
			linkTarget := filepath.Clean(filepath.FromSlash(hdr.Linkname))
			if filepath.IsAbs(linkTarget) {
				continue
			}
			resolved := filepath.Join(filepath.Dir(target), linkTarget)
			rel, err := filepath.Rel(dest, resolved)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				continue
			}
			_ = os.Symlink(filepath.ToSlash(hdr.Linkname), target)
		}
	}
	return nil
}

func writeArchiveDir(tw *tar.Writer, root string, skip map[string]bool) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == "." {
			return nil
		}
		if skip[relSlash] {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		var hdr *tar.Header
		if d.Type()&os.ModeSymlink != 0 {
			link, lerr := os.Readlink(path)
			if lerr != nil {
				return nil
			}
			hdr = &tar.Header{Name: relSlash, Typeflag: tar.TypeSymlink, Linkname: filepath.ToSlash(link), Mode: 0o777}
		} else {
			hdr, err = tar.FileInfoHeader(info, "")
			if err != nil {
				return err
			}
			hdr.Name = relSlash
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(tw, in)
		return err
	})
}

func buildPortableTarGz(stage, dest string) error {
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	err = writeArchiveDir(tw, stage, nil)
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gw.Close()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dest)
}

func buildZipArchive(stage, dest string) error {
	tmp := dest + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(f)
	werr := filepath.WalkDir(stage, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(stage, path)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		if name == "." {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		hdr := &zip.FileHeader{Method: zip.Deflate, UncompressedSize64: uint64(info.Size())}
		hdr.SetMode(info.Mode())
		if d.IsDir() {
			hdr.Name = name + "/"
			hdr.SetMode(info.Mode() | fs.ModeDir)
			w, err := zw.CreateHeader(hdr)
			if err == nil {
				_, err = w.Write(nil)
			}
			return err
		}
		hdr.Name = name
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		_, err = io.Copy(w, in)
		return err
	})
	if werr == nil {
		werr = zw.Close()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(tmp)
		return werr
	}
	return os.Rename(tmp, dest)
}

// ---------------------------------------------------------------------------
// Format builders
// ---------------------------------------------------------------------------

func (m *Manager) buildMsi(ctx context.Context, stage, dest string, target PackageTarget, version string) error {
	if err := requireTool("wixl"); err != nil {
		return err
	}
	wxs, err := generateWxs(stage, target, version)
	if err != nil {
		return err
	}
	buildDir := filepath.Dir(dest)
	wxsPath := filepath.Join(buildDir, "betterdesk-helpdesk.wxs")
	if err := os.WriteFile(wxsPath, wxs, 0o644); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "wixl", "-o", dest, wxsPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clientbuild: wixl failed: %w: %s", err, tailString(stderr.String(), 2000))
	}
	return nil
}

var xmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

type wxsFile struct {
	rel    string
	source string
}

type wxsDir struct {
	id       string
	name     string
	children []*wxsDir
	files    []wxsFile
}

// generateWxs emits a minimal WiX v3 source that installs the staged tree
// under Program Files\BetterDesk, including the bundled helpdesk config.
func generateWxs(stage string, target PackageTarget, version string) ([]byte, error) {
	var files []wxsFile
	err := filepath.WalkDir(stage, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, rerr := filepath.Rel(stage, path)
		if rerr != nil {
			return rerr
		}
		files = append(files, wxsFile{rel: filepath.ToSlash(rel), source: path})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("clientbuild: MSI source tree is empty")
	}
	sort.Slice(files, func(i, j int) bool { return files[i].rel < files[j].rel })

	usedIDs := map[string]bool{"TARGETDIR": true, "ProgramFilesFolder": true, "PFILES": true, "INSTALLDIR": true}
	allocID := func(prefix, key string) string {
		base := prefix + "_" + wxsIdent(key)
		id := base
		for n := 2; usedIDs[id]; n++ {
			id = fmt.Sprintf("%s_%d", base, n)
		}
		usedIDs[id] = true
		return id
	}

	root := &wxsDir{id: "INSTALLDIR", name: "BetterDesk"}
	byPath := map[string]*wxsDir{".": root}
	dirPaths := []string{"."}
	seen := map[string]bool{".": true}
	for _, file := range files {
		p := wxsPathDir(file.rel)
		for p != "." && !seen[p] {
			seen[p] = true
			dirPaths = append(dirPaths, p)
			p = wxsPathDir(p)
		}
	}
	sort.Strings(dirPaths)
	for _, p := range dirPaths[1:] {
		parent := byPath[wxsPathDir(p)]
		child := &wxsDir{id: allocID("dir", p), name: filepath.Base(filepath.FromSlash(p))}
		parent.children = append(parent.children, child)
		byPath[p] = child
	}
	for _, file := range files {
		byPath[wxsPathDir(file.rel)].files = append(byPath[wxsPathDir(file.rel)].files, file)
	}

	var body strings.Builder
	body.WriteString("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n")
	body.WriteString("<Wix xmlns=\"http://schemas.microsoft.com/wix/2006/wi\">\n")
	platform := ""
	if target.Arch == "x86_64" {
		platform = ` Platform="x64"`
	}
	body.WriteString(fmt.Sprintf(
		"  <Product Id=\"*\" Name=\"%s\" Language=\"1033\" Version=\"%s\" Manufacturer=\"BetterDesk\" UpgradeCode=\"%s\">\n",
		xmlEscaper.Replace(packageTitle), msiVersion(version), msiUpgradeCode))
	body.WriteString(fmt.Sprintf("    <Package InstallerVersion=\"200\" Compressed=\"yes\" InstallScope=\"perMachine\"%s/>\n", platform))
	body.WriteString("    <MediaTemplate EmbedCab=\"yes\"/>\n")
	body.WriteString("    <Directory Id=\"TARGETDIR\" Name=\"SourceDir\">\n")
	body.WriteString("      <Directory Id=\"ProgramFilesFolder\" Name=\"PFILES\">\n")
	body.WriteString("        <Directory Id=\"INSTALLDIR\" Name=\"BetterDesk\">\n")
	writeWxsDirTree(&body, root, 5)
	body.WriteString("        </Directory>\n")
	body.WriteString("      </Directory>\n")
	body.WriteString("    </Directory>\n")
	body.WriteString("    <DirectoryRef Id=\"INSTALLDIR\">\n")
	writeWxsDirRefs(&body, root, 3)
	body.WriteString("    </DirectoryRef>\n")
	body.WriteString(fmt.Sprintf("    <Feature Id=\"Main\" Title=\"%s\" Level=\"1\">\n", xmlEscaper.Replace(packageTitle)))
	for _, node := range collectWxsDirs(root) {
		if len(node.files) == 0 {
			continue
		}
		body.WriteString(fmt.Sprintf("      <ComponentRef Id=\"%s\"/>\n", "cmp_"+wxsIdent(node.id)))
	}
	body.WriteString("    </Feature>\n")
	body.WriteString("  </Product>\n")
	body.WriteString("</Wix>\n")
	return []byte(body.String()), nil
}

func wxsPathDir(rel string) string {
	if idx := strings.LastIndex(rel, "/"); idx >= 0 {
		return rel[:idx]
	}
	return "."
}

func collectWxsDirs(node *wxsDir) []*wxsDir {
	out := []*wxsDir{node}
	for _, child := range node.children {
		out = append(out, collectWxsDirs(child)...)
	}
	return out
}

func writeWxsDirTree(body *strings.Builder, node *wxsDir, depth int) {
	indent := strings.Repeat("  ", depth)
	for _, child := range node.children {
		body.WriteString(fmt.Sprintf("%s<Directory Id=\"%s\" Name=\"%s\">\n", indent, child.id, xmlEscaper.Replace(child.name)))
		writeWxsDirTree(body, child, depth+1)
		body.WriteString(indent + "</Directory>\n")
	}
}

func writeWxsDirRefs(body *strings.Builder, node *wxsDir, depth int) {
	indent := strings.Repeat("  ", depth)
	if len(node.files) > 0 {
		compID := "cmp_" + wxsIdent(node.id)
		body.WriteString(fmt.Sprintf("%s<Component Id=\"%s\" Guid=\"%s\">\n", indent, compID, guidFromString("component:"+node.id)))
		for _, file := range node.files {
			body.WriteString(fmt.Sprintf("%s  <File Id=\"fil_%s\" Name=\"%s\" Source=\"%s\"/>\n",
				indent, wxsIdent(file.rel),
				xmlEscaper.Replace(filepath.Base(filepath.FromSlash(file.rel))),
				xmlEscaper.Replace(filepath.ToSlash(file.source))))
		}
		body.WriteString(indent + "</Component>\n")
	}
	for _, child := range node.children {
		body.WriteString(fmt.Sprintf("%s<DirectoryRef Id=\"%s\">\n", indent, child.id))
		writeWxsDirRefs(body, child, depth+1)
		body.WriteString(indent + "</DirectoryRef>\n")
	}
}

func guidFromString(s string) string {
	sum := sha256.Sum256([]byte(s))
	h := strings.ToUpper(hex.EncodeToString(sum[:16]))
	return fmt.Sprintf("{%s-%s-%s-%s-%s}", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

func wxsIdent(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" {
		return "_"
	}
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	return out
}

// msiVersion maps an arbitrary package version onto the MSI x.y.z.w shape.
func msiVersion(version string) string {
	fields := strings.Split(version, ".")
	parts := []string{"0", "0", "0", "0"}
	for i := 0; i < 3 && i < len(fields); i++ {
		n := leadingInt(fields[i])
		if n < 0 || n > 32767 {
			n = 0
		}
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ".")
}

func leadingInt(s string) int {
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return -1
	}
	n, err := strconv.Atoi(s[:end])
	if err != nil {
		return -1
	}
	return n
}

func (m *Manager) buildDeb(ctx context.Context, stage, dest, buildDir string, target PackageTarget, version string) error {
	if err := requireTool("dpkg-deb"); err != nil {
		return err
	}
	root := filepath.Join(buildDir, ".deb-root")
	os.RemoveAll(root)
	defer os.RemoveAll(root)

	appDir := filepath.Join(root, "opt", "betterdesk")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	if err := copyDir(stage, appDir); err != nil {
		return err
	}
	debianDir := filepath.Join(root, "DEBIAN")
	if err := os.MkdirAll(debianDir, 0o755); err != nil {
		return err
	}
	control := strings.Join([]string{
		"Package: " + packageName,
		"Version: " + version,
		"Architecture: " + debArchitectures[target.Arch],
		"Maintainer: " + packageMaintainer,
		"Description: BetterDesk Helpdesk client",
		" Embedded helpdesk client with signed server configuration.",
		"",
	}, "\n")
	if err := os.WriteFile(filepath.Join(debianDir, "control"), []byte(control), 0o644); err != nil {
		return err
	}
	postinst := `#!/bin/sh
# Relocate the bundled connection config into the user secret store and
# delete the plaintext copy. Non-fatal: without a keyring the client migrates
# the bundled file on first run.
set -e
CONFIG="/opt/betterdesk/helpdesk/config.b64"
SCRIPT="/opt/betterdesk/helpdesk/setup.sh"
if [ -f "$CONFIG" ] && [ -f "$SCRIPT" ]; then
	sh "$SCRIPT" "$CONFIG" || true
fi
`
	if err := os.WriteFile(filepath.Join(debianDir, "postinst"), []byte(postinst), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(appDir, "betterdesk")); err == nil {
		binDir := filepath.Join(root, "usr", "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			return err
		}
		_ = os.Symlink("/opt/betterdesk/betterdesk", filepath.Join(binDir, "betterdesk"))
	}

	cmd := exec.CommandContext(ctx, "dpkg-deb", "--build", root, dest)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clientbuild: dpkg-deb failed: %w: %s", err, tailString(stderr.String(), 2000))
	}
	return nil
}

// rpmVersionSanitize keeps rpmbuild happy: dashes would read as version-release.
func rpmVersionSanitize(version string) string {
	var b strings.Builder
	for _, r := range version {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '+', r == '~':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	return b.String()
}

func (m *Manager) buildRpm(ctx context.Context, stage, dest, buildDir string, target PackageTarget, version string) error {
	if err := requireTool("rpmbuild"); err != nil {
		return err
	}
	top := filepath.Join(buildDir, ".rpm-top")
	os.RemoveAll(top)
	defer os.RemoveAll(top)
	for _, d := range []string{"BUILD", "RPMS", "SPECS", "SOURCES", "BUILDROOT"} {
		if err := os.MkdirAll(filepath.Join(top, d), 0o755); err != nil {
			return err
		}
	}
	if err := copyDir(stage, filepath.Join(top, "SOURCES", "app")); err != nil {
		return err
	}

	rpmVersion := rpmVersionSanitize(version)
	buildArch := target.Arch
	date := time.Now().UTC().Format("Mon Jan 2 2006")
	spec := strings.Join([]string{
		"Name: " + packageName,
		"Version: " + rpmVersion,
		"Release: 1",
		"Summary: BetterDesk Helpdesk client",
		"License: " + packageLicense,
		"BuildArch: " + buildArch,
		"%description",
		"BetterDesk Helpdesk client with signed server configuration.",
		"%prep",
		"%build",
		"%install",
		"mkdir -p %{buildroot}/opt/betterdesk",
		"cp -a %{_sourcedir}/app/. %{buildroot}/opt/betterdesk/",
		"mkdir -p %{buildroot}/usr/bin",
		"ln -sf /opt/betterdesk/betterdesk %{buildroot}/usr/bin/betterdesk",
		"%files",
		"/opt/betterdesk",
		"/usr/bin/betterdesk",
		"%post",
		"sh /opt/betterdesk/helpdesk/setup.sh /opt/betterdesk/helpdesk/config.b64 || true",
		"%changelog",
		fmt.Sprintf("* %s BetterDesk <support@betterdesk.local> - %s-1", date, rpmVersion),
		"- Build signed BetterDesk Helpdesk client.",
		"",
	}, "\n")
	specPath := filepath.Join(top, "SPECS", "betterdesk-helpdesk.spec")
	if err := os.WriteFile(specPath, []byte(spec), 0o644); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "rpmbuild", "--define", "_topdir "+top, "-bb", specPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clientbuild: rpmbuild failed: %w: %s", err, tailString(stderr.String(), 2000))
	}
	matches, err := filepath.Glob(filepath.Join(top, "RPMS", "*", "*.rpm"))
	if err != nil || len(matches) == 0 {
		return fmt.Errorf("clientbuild: rpmbuild produced no RPM in %s", filepath.Join(top, "RPMS"))
	}
	if err := os.Rename(matches[0], dest); err != nil {
		return err
	}
	return nil
}

func (m *Manager) buildArch(ctx context.Context, stage, dest, buildDir string, target PackageTarget, version string) error {
	if err := requireTool("zstd"); err != nil {
		return err
	}
	root := filepath.Join(buildDir, ".arch-root")
	os.RemoveAll(root)
	defer os.RemoveAll(root)

	appDir := filepath.Join(root, "opt", "betterdesk")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}
	if err := copyDir(stage, appDir); err != nil {
		return err
	}
	pkginfo := strings.Join([]string{
		"pkgname = " + packageName,
		"pkgbase = " + packageName,
		"pkgver = " + rpmVersionSanitize(version) + "-1",
		"pkgdesc = BetterDesk Helpdesk client",
		"url = " + packageURL,
		"builddate = " + strconv.FormatInt(time.Now().Unix(), 10),
		"packager = BetterDesk",
		"arch = " + target.Arch,
		"",
	}, "\n")
	pkginfoPath := filepath.Join(root, ".PKGINFO")
	if err := os.WriteFile(pkginfoPath, []byte(pkginfo), 0o644); err != nil {
		return err
	}

	tarPath := filepath.Join(buildDir, ".arch.tar")
	os.Remove(tarPath)
	defer os.Remove(tarPath)
	tarFile, err := os.Create(tarPath)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(tarFile)
	// pacman expects .PKGINFO as the first archive entry.
	pkgInfoData, err := os.ReadFile(pkginfoPath)
	if err != nil {
		tarFile.Close()
		return err
	}
	hdr := &tar.Header{Name: ".PKGINFO", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(pkgInfoData))}
	if err := tw.WriteHeader(hdr); err != nil {
		tarFile.Close()
		return err
	}
	if _, err := tw.Write(pkgInfoData); err != nil {
		tarFile.Close()
		return err
	}
	skip := map[string]bool{".PKGINFO": true}
	if err := writeArchiveDir(tw, root, skip); err != nil {
		tarFile.Close()
		return err
	}
	if err := tw.Close(); err != nil {
		tarFile.Close()
		return err
	}
	if err := tarFile.Close(); err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, "zstd", "-qf", "-o", dest, tarPath)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("clientbuild: zstd failed: %w: %s", err, tailString(stderr.String(), 2000))
	}
	return nil
}

// ---------------------------------------------------------------------------
// Small filesystem helpers
// ---------------------------------------------------------------------------

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, lerr := os.Readlink(path)
			if lerr != nil {
				return nil
			}
			_ = os.Remove(target)
			_ = os.Symlink(link, target)
			return nil
		}
		return copyFile(path, target)
	})
}

func tailString(s string, max int) string {
	s = strings.TrimSpace(s)
	if len(s) <= max {
		return s
	}
	return "..." + s[len(s)-max:]
}
