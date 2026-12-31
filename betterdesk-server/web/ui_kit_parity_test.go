package web

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestConsoleKitMatchesNodeConsole(t *testing.T) {
	nodePath := filepath.Join("..", "..", "web-nodejs", "public", "css", "console-kit.css")
	goPath := filepath.Join("assets", "css", "console-kit.css")
	nodeBytes, err := os.ReadFile(nodePath)
	if err != nil {
		t.Fatalf("read Node console kit: %v", err)
	}
	goBytes, err := os.ReadFile(goPath)
	if err != nil {
		t.Fatalf("read Go console kit: %v", err)
	}
	if sha256.Sum256(nodeBytes) != sha256.Sum256(goBytes) {
		t.Fatal("console-kit.css differs between web-nodejs and betterdesk-server; run npm run kit:sync")
	}
}

func TestConsoleKitDefinesCanonicalComponents(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "css", "console-kit.css"))
	if err != nil {
		t.Fatal(err)
	}
	kit := string(raw)
	for _, selector := range []string{
		".btn", ".btn-primary", ".btn-secondary", ".btn-ghost", ".btn-danger",
		".form-group", ".form-label", ".form-input", ".form-select", ".form-textarea",
		".form-hint", ".form-error", ".search-field", ".form-check", ".switch",
		".choice-card", ".segmented", ".ui-tabs", ".ui-tab.is-active",
		".page-header", ".toolbar", ".data-table", ".pagination", ".badge",
		".inline-note", ".empty-state", ".modal", ".toast", ".summary-list",
		".wizard-steps",
	} {
		if !strings.Contains(kit, selector) {
			t.Errorf("console-kit.css missing %s", selector)
		}
	}
	for _, banned := range []string{"gradient(", "backdrop-filter", "animation:"} {
		if strings.Contains(kit, banned) {
			t.Errorf("console-kit.css must stay flat, found %q", banned)
		}
	}
}

func TestConsoleKitHidesClosedModalOverlays(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "css", "console-kit.css"))
	if err != nil {
		t.Fatal(err)
	}
	kit := string(raw)
	base := regexp.MustCompile(`(?s)\.modal-overlay,\s*\.ui-modal-overlay\s*\{[^}]*\}`).FindString(kit)
	if base == "" {
		t.Fatal("console-kit.css missing modal overlay base rule")
	}
	if !strings.Contains(base, "display: none") || strings.Contains(base, "display: flex") {
		t.Fatalf("closed modal overlays must stay hidden, got: %s", base)
	}
	for _, selector := range []string{".modal-overlay.open", ".ui-modal-overlay.open"} {
		re := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(selector) + `[^{]*\{[^}]*display:\s*flex;`)
		if !re.MatchString(kit) {
			t.Errorf("console-kit.css must show %s overlays", selector)
		}
	}
	uiJS, err := os.ReadFile(filepath.Join("assets", "js", "ui.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(uiJS), "modal-overlay ui-modal-overlay open") {
		t.Fatal("ui.js must add the open class to dynamically created modal overlays")
	}
}

func TestGoAppLayoutLoadsConsoleKitAfterPageStyles(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("templates", "layouts", "app.html"))
	if err != nil {
		t.Fatal(err)
	}
	layout := string(raw)
	stylesAt := strings.Index(layout, "{{range .Styles}}")
	kitAt := strings.Index(layout, `/css/console-kit.css`)
	if stylesAt < 0 || kitAt < 0 || kitAt < stylesAt {
		t.Fatal("app.html must load console-kit.css after page styles")
	}
}

// TestDeploymentPageUsesKitControlsAndPinnedSidebar keeps the Deployment Center
// on the shared console kit: buttons, badges and modal controls come from
// console-kit.css, the page sheet stays flat, and the pinned sidebar button is
// styled identically in both console trees.
func TestDeploymentPageUsesKitControlsAndPinnedSidebar(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "css", "deployment.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	banned := regexp.MustCompile(`(?m)(^|\})\s*\.(btn|btn-primary|btn-secondary|btn-ghost|btn-danger|form-input|form-select|form-textarea|search-field|badge|modal)\b`)
	if match := banned.FindString(css); match != "" {
		t.Errorf("deployment.css must not redefine console-kit controls, found %q", strings.TrimSpace(match))
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("deployment.css must stay flat (no gradients/backdrop-filter)")
	}

	for _, tree := range []string{
		filepath.Join("assets", "css", "ux35.css"),
		filepath.Join("..", "..", "web-nodejs", "public", "css", "ux35.css"),
	} {
		sheet, err := os.ReadFile(tree)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(sheet), ".ux35-sidebar-footer .ux35-sidebar-deploy") {
			t.Errorf("%s missing the pinned sidebar deploy rule", tree)
		}
	}
}
