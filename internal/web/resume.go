package web

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/tecnologer/dns-home/internal/auth"
)

// settingsPage is the settings page's path.
const settingsPage = "/settings"

// resumeNotice says that a form submitted after the session ended wasn't saved, above the form shown again.
const resumeNotice = "Your session ended before this was saved. Check it and save again."

// signIn answers a request that needs a session it doesn't have. A page load goes to the
// login page, which comes back to it. A submitted form can't be redirected, so the login page
// is shown in its place, carrying the form's fields when they can be shown again after login.
// Nothing submitted is ever saved by the login: the admin checks it and saves again.
func (web *Web) signIn(writer http.ResponseWriter, req *http.Request) {
	if req.Method == http.MethodGet {
		http.Redirect(writer, req, "/login?next="+url.QueryEscape(req.URL.Path), http.StatusSeeOther)
		return
	}

	form := ""

	if _, keepForm := returnTo(req.URL.Path); keepForm {
		// A form that isn't multipart fails with ErrNotMultipart but still fills PostForm. An
		// uploaded icon can't be carried, so the admin picks it again.
		_ = req.ParseMultipartForm(maxBodyBytes)
		form = req.PostForm.Encode()
	}

	web.renderLogin(writer, req, http.StatusUnauthorized, "", req.URL.Path, form)
}

// renderLogin shows the login page. next is where the admin was going, and form the fields of
// the unsaved form they sent there, both carried through the login as hidden fields.
func (web *Web) renderLogin(writer http.ResponseWriter, req *http.Request, status int, errMsg, next, form string) {
	var warnings []string
	if web.sessionEnded(req) {
		warnings = []string{"your session ended. Sign in again to carry on where you left off."}
	}

	web.render(writer, status, "login.html", map[string]any{
		"Title": titleSignIn, "Error": errMsg, "Warnings": warnings, "Next": next, "Form": form,
	})
}

// sessionEnded is whether req carries a session cookie that is no longer valid: it timed out,
// or dns-home restarted. Logging out deletes the cookie.
func (web *Web) sessionEnded(req *http.Request) bool {
	_, err := req.Cookie(auth.SessionCookie)

	return err == nil && !web.signedIn(req)
}

// resumeAfterLogin sends the admin who just signed in back where they were going: the page,
// or the unsaved form they had sent, shown again and still unsaved.
func (web *Web) resumeAfterLogin(writer http.ResponseWriter, req *http.Request) {
	next := req.PostFormValue("next")
	page, keepForm := returnTo(next)

	form, err := url.ParseQuery(req.PostFormValue("form"))
	if !keepForm || err != nil || len(form) == 0 {
		http.Redirect(writer, req, page, http.StatusSeeOther)
		return
	}

	switch page {
	case settingsPage:
		web.renderSettings(writer, http.StatusOK, resumeNotice, "", form)
		return
	case addPage:
		web.renderAdd(writer, http.StatusOK, resumeNotice, "", deviceInputFrom(form, ""))
		return
	}

	web.renderDevices(req.Context(), writer, http.StatusOK, resumeNotice, "", deviceInputFrom(form, editedDevice(next)))
}

// returnTo is the page to land on after signing in on the way to path, and whether a form
// posted to path can be shown there again. Only the device and DNS settings forms can: the
// others hold secrets or are a single button. Any other path lands on the devices page.
func returnTo(path string) (string, bool) {
	switch {
	case path == settingsPage:
		return settingsPage, true
	case strings.HasPrefix(path, "/settings/"):
		return settingsPage, false
	case path == addPage:
		return addPage, false
	case path == "/devices":
		return addPage, true
	case editedDevice(path) != "":
		return "/", true
	default:
		return "/", false
	}
}

// editedDevice is the name of the device whose edit form posts to path, or "".
func editedDevice(path string) string {
	name, found := strings.CutPrefix(path, "/devices/")
	if !found || strings.Contains(name, "/") {
		return ""
	}

	return name
}

// sessionPing keeps the session alive for app.js while the admin works on a page, and tells
// it whether the session has ended.
func (web *Web) sessionPing(writer http.ResponseWriter, req *http.Request) {
	if !web.signedIn(req) {
		writer.WriteHeader(http.StatusUnauthorized)
		return
	}

	writer.WriteHeader(http.StatusNoContent)
}
