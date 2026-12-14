package web

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	customID      = "custom"
	returnReview  = "review"
	useRecommends = "recommended"
)

const (
	errCustomEmpty     = i18n.MessageError("enter at least one server address, or pick a provider")
	errUnknownProvider = i18n.MessageError("pick a provider")
)

// dnsChoice is what the Custom steps carry between pages, in the query and in hidden fields,
// until Review saves it. Every step parses it again, so nothing in it is trusted.
type dnsChoice struct {
	Domain   string
	Provider string // a preset ID, or customID
	Custom   string // the addresses typed for customID, as typed
}

func choiceFrom(values url.Values) dnsChoice {
	return dnsChoice{
		Domain:   strings.TrimSpace(values.Get("domain")),
		Provider: values.Get("provider"),
		Custom:   values.Get("custom_upstreams"),
	}
}

// postedChoice reads the choice from a POSTed form. A body that doesn't parse leaves the
// choice empty, which every step then rejects.
func postedChoice(req *http.Request) dnsChoice {
	_ = req.ParseForm()

	return choiceFrom(req.PostForm)
}

// savedChoice is the choice the saved settings make, to prefill Custom.
func savedChoice(state store.State) dnsChoice {
	if preset, found := presetFor(state.Upstreams); found {
		return dnsChoice{Domain: state.Domain, Provider: preset.ID}
	}

	return dnsChoice{Domain: state.Domain, Provider: customID, Custom: hosts(state.Upstreams)}
}

// upstreams returns the list the provider stands for. A preset never reads Custom.
func (choice dnsChoice) upstreams() ([]string, error) {
	if choice.Provider == customID {
		if strings.TrimSpace(choice.Custom) == "" {
			return nil, errCustomEmpty
		}

		return parseUpstreams(choice.Custom)
	}

	for _, preset := range store.UpstreamPresets() {
		if preset.ID == choice.Provider {
			return preset.Upstreams, nil
		}
	}

	return nil, errUnknownProvider
}

func parseUpstreams(raw string) ([]string, error) {
	_, upstreams, err := parseDNS(store.DefaultDomain, raw)

	return upstreams, err
}

// query is the choice as URL values, plus return when it's set.
func (choice dnsChoice) query(ret string) string {
	values := url.Values{}

	for key, value := range map[string]string{
		"domain": choice.Domain, "provider": choice.Provider, "custom_upstreams": choice.Custom, "return": ret,
	} {
		if value != "" && (key != "custom_upstreams" || choice.Provider == customID) {
			values.Set(key, value)
		}
	}

	return values.Encode()
}

// returnTarget is where a step goes after it validates: back to Review when it was opened
// from there, else to next.
func returnTarget(ret, next string) string {
	if ret == returnReview {
		return "/setup/review"
	}

	return next
}

// --- Domain ---

func (web *Web) setupDomainGet(writer http.ResponseWriter, req *http.Request) {
	choice := choiceFrom(req.URL.Query())
	if choice.Domain == "" {
		choice = withDNS(choice, savedChoice(web.store.Snapshot()))
	}

	web.renderDomain(writer, http.StatusOK, choice, req.URL.Query().Get("return"), "")
}

func (web *Web) setupDomainPost(writer http.ResponseWriter, req *http.Request) {
	choice := postedChoice(req)
	if req.PostFormValue("use") == useRecommends {
		choice.Domain = store.DefaultDomain
	}

	ret := req.PostFormValue("return")

	domain, err := store.NormalizeDomain(choice.Domain)
	if err != nil {
		web.renderDomain(writer, http.StatusBadRequest, choice, ret, sentence(err))
		return
	}

	choice.Domain = domain
	http.Redirect(writer, req, returnTarget(ret, "/setup/upstreams")+"?"+choice.query(""), http.StatusSeeOther)
}

func (web *Web) renderDomain(writer http.ResponseWriter, status int, choice dnsChoice, ret, errMsg string) {
	web.render(writer, status, "setup-domain.html", map[string]any{
		"Title": "Setup · Domain", "Error": errMsg, "Steps": setupSteps(phaseDNS, ""), "Choice": choice, "Return": returnOf(ret),
		"Back": backFrom(ret, choice, "/setup/mode"),
	})
}

// --- DNS provider ---

func (web *Web) setupUpstreamsGet(writer http.ResponseWriter, req *http.Request) {
	choice := choiceFrom(req.URL.Query())

	_, err := store.NormalizeDomain(choice.Domain)
	if err != nil {
		http.Redirect(writer, req, "/setup/domain", http.StatusSeeOther)
		return
	}

	if choice.Provider == "" {
		choice = withDNS(savedChoice(web.store.Snapshot()), choice)
	}

	web.renderUpstreams(writer, http.StatusOK, choice, req.URL.Query(), "")
}

func (web *Web) setupUpstreamsPost(writer http.ResponseWriter, req *http.Request) {
	choice := postedChoice(req)
	if req.PostFormValue("use") == useRecommends {
		choice.Provider = store.UpstreamPresets()[0].ID
	}

	ret := req.PostFormValue("return")

	_, err := choice.upstreams()
	if err != nil {
		web.renderUpstreams(writer, http.StatusBadRequest, choice, url.Values{"return": {ret}}, sentence(err))
		return
	}

	http.Redirect(writer, req, "/setup/review?"+choice.query(""), http.StatusSeeOther)
}

// setupSpeedTest runs Test speed and shows the step again with the results in its query.
func (web *Web) setupSpeedTest(writer http.ResponseWriter, req *http.Request) {
	choice := postedChoice(req)
	ids, targets := speedTargets(choice)

	key := strings.Join(targets[customID], " ")
	encoded, measuredAt := web.speed.run(req.Context(), time.Now(), key, func(ctx context.Context) string {
		var addrs []string
		for _, id := range ids {
			addrs = append(addrs, targets[id]...)
		}

		return encodeSpeed(ids, targets, web.measure(ctx, addrs))
	})

	query := url.Values{"speed": {encoded}, "at": {strconv.FormatInt(measuredAt.Unix(), 10)}}
	next := url.URL{Path: "/setup/upstreams", RawQuery: choice.query(returnOf(req.PostFormValue("return"))) + "&" + query.Encode()}
	http.Redirect(writer, req, next.String(), http.StatusSeeOther)
}

// renderUpstreams shows the DNS provider step. query brings return and, after Test speed,
// the results.
func (web *Web) renderUpstreams(writer http.ResponseWriter, status int, choice dnsChoice, query url.Values, errMsg string) {
	results, measured := shownSpeed(query, time.Now())
	if errMsg == "" && measured != "" && !anyAnswered(results) {
		errMsg = "None of the providers answered. Check that this server is connected to the internet, then try again."
	}

	options := providerOptions(choice)
	for index := range options {
		options[index].Speed = speedOf(results, options[index].ID)
	}

	// Custom marked but left out of the test: say why, since nothing else would.
	customErr := ""

	_, err := choice.upstreams()
	if measured != "" && choice.Provider == customID && err != nil {
		customErr = err.Error()
	}

	web.render(writer, status, "setup-upstreams.html", map[string]any{
		"Title": "Setup · DNS provider", "Error": errMsg, "Steps": setupSteps(phaseDNS, ""), "Choice": choice, "Return": returnOf(query.Get("return")),
		"Options": options, "CustomChecked": choice.Provider == customID, "CustomSpeed": speedOf(results, customID),
		"CustomError": customErr,
		"Measured":    measured, "Back": "/setup/domain?" + choice.query(""),
	})
}

// --- Review ---

func (web *Web) setupReviewGet(writer http.ResponseWriter, req *http.Request) {
	choice := choiceFrom(req.URL.Query())

	_, err := store.NormalizeDomain(choice.Domain)
	if err != nil {
		http.Redirect(writer, req, "/setup/domain", http.StatusSeeOther)
		return
	}

	_, err = choice.upstreams()
	if err != nil {
		next := url.URL{Path: "/setup/upstreams", RawQuery: choice.query("")}
		http.Redirect(writer, req, next.String(), http.StatusSeeOther)

		return
	}

	web.renderReview(writer, http.StatusOK, choice, "")
}

func (web *Web) setupReviewPost(writer http.ResponseWriter, req *http.Request) {
	choice := postedChoice(req)

	upstreams, err := choice.upstreams()
	if err == nil {
		choice.Domain, upstreams, err = parseDNS(choice.Domain, strings.Join(upstreams, " "))
	}

	if err == nil {
		err = web.saveDNS(choice.Domain, upstreams)
	}

	if err != nil {
		web.renderReview(writer, http.StatusBadRequest, choice, sentence(err))
		return
	}

	http.Redirect(writer, req, "/setup/device?saved=custom", http.StatusSeeOther)
}

func (web *Web) renderReview(writer http.ResponseWriter, status int, choice dnsChoice, errMsg string) {
	var warnings []string
	if warning := domainWarning(choice.Domain); warning != "" {
		warnings = append(warnings, warning)
	}

	upstreams, _ := choice.upstreams()

	web.render(writer, status, "setup-review.html", map[string]any{
		"Title": "Setup · Review", "Error": errMsg, "Steps": setupSteps(phaseDNS, ""), "Choice": choice, "DomainWarnings": warnings,
		"Provider":     providerOption{Label: reviewLabel(choice, upstreams), Policy: policyLine(choice.Provider)},
		"EditDomain":   "/setup/domain?" + choice.query(returnReview),
		"EditProvider": "/setup/upstreams?" + choice.query(returnReview),
		"Back":         "/setup/upstreams?" + choice.query(""),
	})
}

func reviewLabel(choice dnsChoice, upstreams []string) string {
	if preset, found := presetFor(upstreams); found && choice.Provider != customID {
		return preset.Name + ": " + hosts(upstreams)
	}

	return i18n.T("Custom: ") + hosts(upstreams)
}

// --- provider options ---

type providerOption struct {
	ID      string
	Label   string // "Quad9: 9.9.9.9, 149.112.112.112 (default)"
	Policy  string // what it filters, in a sentence
	Checked bool
	Speed   *speedResult // nil: not tested
}

func providerOptions(choice dnsChoice) []providerOption {
	presets := store.UpstreamPresets()
	options := make([]providerOption, 0, len(presets))

	for index, preset := range presets {
		label := preset.Name + ": " + hosts(preset.Upstreams)
		if index == 0 {
			label += i18n.T(" (default)")
		}

		options = append(options, providerOption{
			ID: preset.ID, Label: label, Policy: policyLine(preset.ID), Checked: choice.Provider == preset.ID,
		})
	}

	return options
}

// policyLine says in one sentence what a provider filters.
func policyLine(id string) string {
	switch id {
	case "quad9":
		return "Blocks known malicious sites (malware, phishing)."
	case "google", "cloudflare":
		return "No filtering: answers every name as it is."
	case "adguard":
		return "Blocks ads, trackers and known malicious sites. Some sites or apps may not work fully."
	default:
		return "Your own servers, comma separated. Use two addresses from the same provider. " +
			"Your router is usually a slow choice."
	}
}

// --- small helpers ---

// withDNS fills what choice lacks from saved.
func withDNS(choice, saved dnsChoice) dnsChoice {
	if choice.Domain == "" {
		choice.Domain = saved.Domain
	}

	if choice.Provider == "" {
		choice.Provider, choice.Custom = saved.Provider, saved.Custom
	}

	return choice
}

// returnOf keeps only the return values the wizard knows.
func returnOf(ret string) string {
	if ret == returnReview {
		return ret
	}

	return ""
}

func backFrom(ret string, choice dnsChoice, fallback string) string {
	if ret == returnReview {
		return "/setup/review?" + choice.query("")
	}

	return fallback
}
