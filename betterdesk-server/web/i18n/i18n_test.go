package i18n

import (
	"encoding/json"
	"strings"
	"testing"
)

func leafKeys(t *testing.T, tree map[string]any) []string {
	t.Helper()
	var keys []string
	var walk func(prefix string, node map[string]any)
	walk = func(prefix string, node map[string]any) {
		for key, value := range node {
			full := key
			if prefix != "" {
				full = prefix + "." + key
			}
			if child, ok := value.(map[string]any); ok {
				walk(full, child)
				continue
			}
			keys = append(keys, full)
		}
	}
	walk("", tree)
	return keys
}

// TestLocalesCoverEnglish is the Go replacement for `npm run i18n:check`: every
// key shipped in en.json must exist in every other locale so no page renders a
// raw dot-path in production.
func TestLocalesCoverEnglish(t *testing.T) {
	en := LanguagesForTest(t)
	enKeys := leafKeys(t, en)
	if len(enKeys) == 0 {
		t.Fatal("en.json parsed to zero keys")
	}

	for _, lang := range MetaList() {
		if lang.Code == "en" || !Has(lang.Code) {
			continue
		}
		tree := LanguageForTest(t, lang.Code)
		have := make(map[string]struct{}, len(enKeys))
		for _, key := range leafKeys(t, tree) {
			have[key] = struct{}{}
		}
		var missing []string
		for _, key := range enKeys {
			if _, ok := have[key]; !ok {
				missing = append(missing, key)
			}
		}
		if len(missing) > 0 {
			t.Errorf("%s is missing %d keys, first: %s", lang.Code, len(missing), strings.Join(missing[:min(5, len(missing))], ", "))
		}
	}
}

// TestLocalesUseNestedKeys rejects top-level dotted keys. The runtime loader
// (nestedString in i18n.go) only descends nested objects, so a flat
// "settings.updates_check" entry can never be looked up — yet it still passes
// the leaf-key parity above because leafKeys keeps the raw dotted name. This
// guard caught the H1 updates-tab regression where an insertion helper
// appended ~37 keys at top level and every TOr call silently fell back to
// English.
func TestLocalesUseNestedKeys(t *testing.T) {
	for _, lang := range MetaList() {
		if !Has(lang.Code) {
			continue
		}
		for key := range LanguageForTest(t, lang.Code) {
			if strings.Contains(key, ".") {
				t.Errorf("%s.json carries the flat top-level key %q; move it into its nested group", lang.Code, key)
			}
		}
	}
}

// TestUpdatesKeysResolveNonEnglish is the second half of that regression:
// the updates island must actually translate in another locale, not just
// exist. updates_check/updates_last_check/updates_restarted are distinctive
// enough that an identical value means the lookup fell through to English.
func TestUpdatesKeysResolveNonEnglish(t *testing.T) {
	reg, err := New("en")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	keys := []string{"settings.updates_check", "settings.updates_last_check", "settings.updates_restarted"}
	for _, lang := range MetaList() {
		if lang.Code == "en" || !Has(lang.Code) {
			continue
		}
		for _, key := range keys {
			got := reg.Translate(lang.Code, key)
			if got == "" || got == key {
				t.Errorf("%s %s did not resolve (%q)", lang.Code, key, got)
				continue
			}
			if got == reg.Translate("en", key) {
				t.Errorf("%s %s resolves to the English value %q", lang.Code, key, got)
			}
		}
	}
}

func LanguagesForTest(t *testing.T) map[string]any {
	t.Helper()
	return LanguageForTest(t, "en")
}

func LanguageForTest(t *testing.T, code string) map[string]any {
	t.Helper()
	raw, err := localeFS.ReadFile(code + ".json")
	if err != nil {
		t.Fatalf("read %s: %v", code, err)
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatalf("parse %s: %v", code, err)
	}
	return tree
}

func TestTranslateFallbackAndPlaceholders(t *testing.T) {
	reg, err := New("en")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := reg.Translate("pl", "auth.login_title"); got == "" || got == "auth.login_title" {
		t.Fatalf("pl auth.login_title = %q", got)
	}
	if got := reg.Translate("pl", "no.such.key"); got != "no.such.key" {
		t.Fatalf("missing key = %q, want the key itself", got)
	}
	if got := reg.Translate("en", "common.field_required", "field", "Name"); got != "Name is required" {
		t.Fatalf("placeholder substitution = %q", got)
	}
}

func TestLanguagesSortedAndFiltered(t *testing.T) {
	reg, err := New("en")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	langs := reg.Languages()
	if len(langs) < 20 {
		t.Fatalf("Languages() = %d entries", len(langs))
	}
	for i := 1; i < len(langs); i++ {
		if strings.ToLower(langs[i-1].Native) > strings.ToLower(langs[i].Native) {
			t.Fatalf("Languages() not sorted at %d", i)
		}
	}
	for _, lang := range langs {
		if lang.Code == "he" {
			t.Fatal("Languages() exposed a locale without a JSON file")
		}
	}
}

func TestMergedTranslationsFallsBack(t *testing.T) {
	reg, err := New("en")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	merged := reg.MergedTranslations("pl")
	auth, ok := merged["auth"].(map[string]any)
	if !ok || auth["login"] == "" {
		t.Fatalf("merged translations missing auth.login: %#v", merged["auth"])
	}
	if unknown := reg.MergedTranslations("xx"); len(unknown) == 0 {
		t.Fatal("unknown locale should fall back to the default catalogue")
	}
}
