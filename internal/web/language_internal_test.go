package web

import (
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tecnologer/dns-home/internal/i18n"
)

//nolint:paralleltest // Changes the process-wide language.
func TestLanguagePost(t *testing.T) {
	t.Cleanup(func() { i18n.Select("en") })
	web := startWeb(t)
	_, body := web.get("/setup")
	require.Contains(t, body, "Choose your language")
	require.NotContains(t, body, `name="secret"`)
	require.Contains(t, body, "🇲🇽")
	require.Contains(t, body, "🇺🇸")

	for _, code := range []string{"en", "es"} {
		require.Contains(t, body, `data-heading="`+i18n.Translate(code, "Choose your language")+`"`)
		require.Contains(t, body, `data-continue="`+i18n.Translate(code, "Continue")+`"`)
	}

	require.Equal(t, "en", i18n.Language())
	require.Empty(t, web.ui.store.Snapshot().Language)
	require.Contains(t, body, `value="en" selected`)

	resp, _ := web.post("/setup/language", url.Values{"language": {"unknown"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Empty(t, web.ui.store.Snapshot().Language)

	resp, body = web.post("/setup/language", url.Values{"language": {"es"}})
	require.Equal(t, "es", resp.Header.Get("Content-Language"))
	require.Equal(t, "es", web.ui.store.Snapshot().Language)
	require.Contains(t, body, `lang="es"`)
	require.Contains(t, body, i18n.T("Create admin account"))
	require.Contains(t, body, i18n.T("Device copied"))
	require.NotContains(t, body, "Create admin account")

	_, body = web.post("/setup", url.Values{"password": {"short"}})
	assert.Contains(t, body, sentence(checkNewPassword("short", "")))
	assert.NotContains(t, body, "Use at least")
}

//nolint:paralleltest // Changes the process-wide language.
func TestLanguagePostAfterSetup(t *testing.T) {
	t.Cleanup(func() { i18n.Select("en") })
	web := startWeb(t)
	web.setupAdmin()
	guest := web.withSession("")
	form := url.Values{"language": {"es"}}
	resp, _ := guest.post("/setup/language", form)
	require.Equal(t, http.StatusConflict, resp.StatusCode)
	guest.post("/settings/language", form)
	require.Equal(t, "en", web.ui.store.Snapshot().Language)
	_, body := web.post("/settings/language", form)
	require.Equal(t, "es", web.ui.store.Snapshot().Language)
	assert.Contains(t, body, i18n.T("Settings saved."))
	assert.Contains(t, body, `value="es" selected`)
	_, body = web.post("/settings/language", url.Values{"language": {"en"}})
	assert.Contains(t, body, "Settings saved.")
	assert.Equal(t, "en", web.ui.store.Snapshot().Language)
}
