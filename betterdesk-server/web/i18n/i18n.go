// Package i18n loads the console translation catalogue embedded in the server
// binary. The JSON files are the same files the Node console ships under
// web-nodejs/lang; keys are nested objects addressed with dot paths, and text
// uses {name} placeholders, matching services/i18nService.js.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
)

//go:embed *.json
var localeFS embed.FS

// Language describes one shipped locale. The list mirrors LANGUAGE_META in
// web-nodejs/services/i18nService.js.
type Language struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Native string `json:"native"`
	Flag   string `json:"flag"`
	RTL    bool   `json:"rtl"`
}

var shipped = []Language{
	{Code: "en", Name: "English", Native: "English", Flag: "🇬🇧"},
	{Code: "pl", Name: "Polish", Native: "Polski", Flag: "🇵🇱"},
	{Code: "de", Name: "German", Native: "Deutsch", Flag: "🇩🇪"},
	{Code: "fr", Name: "French", Native: "Français", Flag: "🇫🇷"},
	{Code: "es", Name: "Spanish", Native: "Español", Flag: "🇪🇸"},
	{Code: "it", Name: "Italian", Native: "Italiano", Flag: "🇮🇹"},
	{Code: "pt", Name: "Portuguese", Native: "Português", Flag: "🇵🇹"},
	{Code: "nl", Name: "Dutch", Native: "Nederlands", Flag: "🇳🇱"},
	{Code: "zh", Name: "Chinese", Native: "中文", Flag: "🇨🇳"},
	{Code: "ja", Name: "Japanese", Native: "日本語", Flag: "🇯🇵"},
	{Code: "ko", Name: "Korean", Native: "한국어", Flag: "🇰🇷"},
	{Code: "ar", Name: "Arabic", Native: "العربية", Flag: "🇸🇦", RTL: true},
	{Code: "he", Name: "Hebrew", Native: "עברית", Flag: "🇮🇱", RTL: true},
	{Code: "ru", Name: "Russian", Native: "Русский", Flag: "🇷🇺"},
	{Code: "uk", Name: "Ukrainian", Native: "Українська", Flag: "🇺🇦"},
	{Code: "tr", Name: "Turkish", Native: "Türkçe", Flag: "🇹🇷"},
	{Code: "hi", Name: "Hindi", Native: "हिन्दी", Flag: "🇮🇳"},
	{Code: "sv", Name: "Swedish", Native: "Svenska", Flag: "🇸🇪"},
	{Code: "nb", Name: "Norwegian", Native: "Norsk", Flag: "🇳🇴"},
	{Code: "da", Name: "Danish", Native: "Dansk", Flag: "🇩🇰"},
	{Code: "fi", Name: "Finnish", Native: "Suomi", Flag: "🇫🇮"},
	{Code: "cs", Name: "Czech", Native: "Čeština", Flag: "🇨🇿"},
	{Code: "hu", Name: "Hungarian", Native: "Magyar", Flag: "🇭🇺"},
	{Code: "ro", Name: "Romanian", Native: "Română", Flag: "🇷🇴"},
	{Code: "th", Name: "Thai", Native: "ไทย", Flag: "🇹🇭"},
	{Code: "vi", Name: "Vietnamese", Native: "Tiếng Việt", Flag: "🇻🇳"},
	{Code: "id", Name: "Indonesian", Native: "Bahasa Indonesia", Flag: "🇮🇩"},
	{Code: "zh-TW", Name: "Chinese (Traditional)", Native: "繁體中文", Flag: "🇹🇼"},
}

var codePattern = regexp.MustCompile(`^[a-z]{2,8}(-[A-Z][a-zA-Z]{1,7})?$`)

// Registry caches parsed locales. Only the default locale is parsed eagerly;
// the rest are decoded on first use so a request in English never pays for
// 7.8 MB of JSON.
type Registry struct {
	defaultCode string

	mu      sync.RWMutex
	locales map[string]map[string]any
}

// New parses the default locale and returns a registry. defaultCode falls back
// to "en" when the requested locale is not shipped.
func New(defaultCode string) (*Registry, error) {
	if !Has(defaultCode) {
		defaultCode = "en"
	}
	r := &Registry{defaultCode: defaultCode, locales: make(map[string]map[string]any)}
	if _, err := r.load(defaultCode); err != nil {
		return nil, err
	}
	return r, nil
}

// Has reports whether code is a shipped locale with a valid code shape.
func Has(code string) bool {
	if !codePattern.MatchString(code) {
		return false
	}
	_, err := localeFS.ReadFile(code + ".json")
	return err == nil
}

// DefaultCode returns the registry fallback locale.
func (r *Registry) DefaultCode() string { return r.defaultCode }

// Languages returns the shipped locales, sorted by native name like the Node
// console's available language list.
func (r *Registry) Languages() []Language {
	out := make([]Language, 0, len(shipped))
	for _, lang := range shipped {
		if Has(lang.Code) {
			out = append(out, lang)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return strings.ToLower(out[i].Native) < strings.ToLower(out[j].Native)
	})
	return out
}

// MetaList returns the declared locale table, including entries whose JSON file
// is not shipped in this build. Callers that serve content should use Has.
func MetaList() []Language { return append([]Language(nil), shipped...) }

// Meta returns the metadata for a shipped locale.
func Meta(code string) (Language, bool) {
	for _, lang := range shipped {
		if lang.Code == code {
			return lang, Has(code)
		}
	}
	return Language{}, false
}

func (r *Registry) load(code string) (map[string]any, error) {
	if !codePattern.MatchString(code) {
		return nil, fmt.Errorf("i18n: invalid locale %q", code)
	}
	r.mu.RLock()
	tree, ok := r.locales[code]
	r.mu.RUnlock()
	if ok {
		return tree, nil
	}
	raw, err := localeFS.ReadFile(code + ".json")
	if err != nil {
		return nil, fmt.Errorf("i18n: locale %q: %w", code, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("i18n: locale %q: %w", code, err)
	}
	r.mu.Lock()
	r.locales[code] = parsed
	r.mu.Unlock()
	return parsed, nil
}

// Translate resolves a dot-separated key for code. Missing keys fall back to
// the default locale and then to the key itself, matching the Node service.
// vars are alternating name/value pairs substituted into {name} placeholders.
func (r *Registry) Translate(code, key string, vars ...string) string {
	tree, err := r.load(code)
	if err != nil {
		return key
	}
	value, ok := nestedString(tree, key)
	if !ok {
		if code != r.defaultCode {
			if fallback, loadErr := r.load(r.defaultCode); loadErr == nil {
				value, ok = nestedString(fallback, key)
			}
		}
		if !ok {
			return key
		}
	}
	for i := 0; i+1 < len(vars); i += 2 {
		value = strings.ReplaceAll(value, "{"+vars[i]+"}", vars[i+1])
	}
	return value
}

// MergedTranslations returns the locale tree deep-merged over the default
// locale. It is used by the JSON endpoint that feeds client-side islands and
// mirrors TranslationManager.getMergedTranslations.
func (r *Registry) MergedTranslations(code string) map[string]any {
	base, err := r.load(r.defaultCode)
	if err != nil {
		return map[string]any{}
	}
	if code == r.defaultCode || code == "" {
		return deepCopy(base)
	}
	overlay, err := r.load(code)
	if err != nil {
		return deepCopy(base)
	}
	return deepMerge(deepCopy(base), overlay)
}

func nestedString(tree map[string]any, key string) (string, bool) {
	var current any = tree
	for _, part := range strings.Split(key, ".") {
		if part == "__proto__" || part == "prototype" || part == "constructor" {
			return "", false
		}
		object, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		current, ok = object[part]
		if !ok {
			return "", false
		}
	}
	value, ok := current.(string)
	return value, ok
}

func deepCopy(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for key, value := range in {
		if child, ok := value.(map[string]any); ok {
			out[key] = deepCopy(child)
			continue
		}
		out[key] = value
	}
	return out
}

func deepMerge(base, overlay map[string]any) map[string]any {
	for key, value := range overlay {
		if key == "__proto__" || key == "prototype" || key == "constructor" {
			continue
		}
		childOverlay, overlayIsObject := value.(map[string]any)
		childBase, baseIsObject := base[key].(map[string]any)
		if overlayIsObject && baseIsObject {
			base[key] = deepMerge(childBase, childOverlay)
			continue
		}
		base[key] = value
	}
	return base
}
