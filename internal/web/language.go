package web

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

func browserMessages() string {
	messages := map[string]string{}
	for _, text := range []string{
		"Device copied",
		"Couldn't copy: the browser blocked the clipboard",
		"Testing…",
		"Your session has ended. Saving will ask you to sign in, and then shows your changes again.",
		"Scanning your network…",
		"Sign in again to scan your network.",
		"Couldn't refresh the device list. Try again.",
		"Device list updated.",
		"Choose icon",
		"Your session ends in {time} unless you stay signed in.",
	} {
		messages[text] = i18n.T(text)
	}

	data, err := json.Marshal(messages)
	if err != nil {
		return "{}"
	}

	return string(data)
}

func (web *Web) languagePost(writer http.ResponseWriter, req *http.Request) {
	setup := req.URL.Path == "/setup/language"
	if setup && !localClient(req) {
		http.Error(writer, i18n.T("setup is only available from the local network"), http.StatusForbidden)
		return
	}

	code := req.PostFormValue("language")
	if !i18n.Supported(code) {
		http.Error(writer, i18n.T("Unsupported language."), http.StatusBadRequest)
		return
	}
	// Serialize persistence and activation so concurrent saves cannot diverge.
	web.languageMu.Lock()

	err := web.store.Update(func(state *store.State) error {
		if setup && state.Admin != nil {
			return errAlreadySetUp
		}

		state.Language = code

		return nil
	})
	if err == nil {
		i18n.Select(code)
	}
	web.languageMu.Unlock()

	if errors.Is(err, errAlreadySetUp) {
		web.renderAlreadySetUp(writer)
		return
	}

	if err != nil {
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}

	if setup {
		http.Redirect(writer, req, "/setup", http.StatusSeeOther)
		return
	}

	http.Redirect(writer, req, "/settings?saved=settings", http.StatusSeeOther)
}
