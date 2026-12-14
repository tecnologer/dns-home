# Adding a language

1. Copy `locales/es.json` to a new file such as `locales/fr.json`. The filename without the extension is the language tag. Use a standard language tag suitable for HTML `lang`.
2. Set `name` to the language's native name and replace `flag` with the corresponding flag emoji, or omit it. Translate only the values under `messages`. Keep formatting verbs such as `%q`, `%w` and `%s` in order, preserve `{time}`, and retain leading or trailing spaces.
3. Run `go test -race ./...` and rebuild the binary. The setup wizard and Settings discover embedded catalogs automatically.

English source text doubles as the lookup key and fallback. Omit untranslated entries. In Go, use `i18n.T` before formatting and `i18n.MessageError` for sentinel errors. In templates, use `{{tr "Save changes"}}`. Register new JavaScript messages in `internal/web/language.go` and call `tr` in `app.js`. Keep user input and structured log field names outside translations.
