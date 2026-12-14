// Package i18n translates application messages using the server's saved language.
package i18n

import (
	"embed"
	"encoding/json"
	"path"
	"strings"
	"sync/atomic"
)

//go:embed locales/*.json
var files embed.FS

type catalog struct {
	Flag     string            `json:"flag"`
	Name     string            `json:"name"`
	Messages map[string]string `json:"messages"`
}

var (
	catalogs = load()               //nolint:gochecknoglobals // Immutable embedded catalogs shared by all callers.
	selected atomic.Pointer[string] //nolint:gochecknoglobals // One server-wide language, including background tasks.
)

func load() map[string]catalog {
	entries, err := files.ReadDir("locales")
	if err != nil {
		panic(err)
	}

	languages := make(map[string]catalog, len(entries))
	for _, entry := range entries {
		data, err := files.ReadFile(path.Join("locales", entry.Name()))
		if err != nil {
			panic(err)
		}

		var lang catalog

		err = json.Unmarshal(data, &lang)
		if err != nil {
			panic(err)
		}

		languages[strings.TrimSuffix(entry.Name(), ".json")] = lang
	}

	return languages
}

func Languages() map[string]string {
	names := make(map[string]string, len(catalogs))
	for code, lang := range catalogs {
		names[code] = strings.TrimSpace(lang.Flag + " " + lang.Name)
	}

	return names
}

func Supported(code string) bool {
	_, ok := catalogs[code]
	return ok
}

func Select(code string) {
	if !Supported(code) {
		code = "en"
	}

	selected.Store(&code)
}

func Language() string {
	if code := selected.Load(); code != nil {
		return *code
	}

	return "en"
}

// T falls back to the English source text for missing messages.
func T(text string) string {
	return Translate(Language(), text)
}

// Translate previews a language without changing the server preference.
func Translate(code, text string) string {
	if translated := catalogs[code].Messages[text]; translated != "" {
		return translated
	}

	return text
}

// MessageError is an error whose identity stays stable across language changes.
type MessageError string

func (msg MessageError) Error() string { return T(string(msg)) }
