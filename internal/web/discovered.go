package web

import (
	"net/http"
	"slices"

	"github.com/tecnologer/dns-home/internal/discover"
	"github.com/tecnologer/dns-home/internal/store"
)

// addPage is where a device is added: the devices on the network to pick from, and the form.
const addPage = "/add"

func (web *Web) addGet(writer http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	hasDevices := len(web.store.Snapshot().Devices) > 0

	var prefill deviceInput

	switch {
	case query.Get("discovered") != "":
		prefill = web.discoveredDevice(query.Get("discovered"))
	case query.Get("prefill") == prefillServer:
		prefill, _ = web.serverDevice(req.Context())
	}

	web.renderAdd(writer, http.StatusOK, "", setupMessage(query.Get("setup"), hasDevices), prefill)
}

// renderAdd shows the add page with submitted in the form, and errMsg or msg above it.
func (web *Web) renderAdd(writer http.ResponseWriter, status int, errMsg, msg string, submitted deviceInput) {
	state := web.store.Snapshot()
	data := map[string]any{
		"Title": "Add device", "Nav": true, "Error": errMsg, "Msg": msg, "Domain": state.Domain,
		"New": newDeviceInput(submitted, web.tlsProxy), "Private": submitted.Private,
	}
	web.addDiscovered(data, state)

	web.render(writer, status, "add.html", data)
}

// discoveredScan sweeps the network, names what's new, and answers with just the list of
// discovered devices, which app.js swaps into the add page.
func (web *Web) discoveredScan(writer http.ResponseWriter, req *http.Request) {
	if web.discover == nil {
		http.NotFound(writer, req)
		return
	}

	web.arp.Rescan(req.Context())
	web.discover.Scan(req.Context())

	data := map[string]any{}
	web.addDiscovered(data, web.store.Snapshot())

	web.render(writer, http.StatusOK, "discovered", data)
}

// addDiscovered adds the discovered devices to a page's data, when discovery runs.
func (web *Web) addDiscovered(data map[string]any, state store.State) {
	if web.discover == nil {
		return
	}

	shown, ignored := discover.Pending(web.discover.RecentHosts(), state)

	var active, disconnected []discover.Host

	for _, host := range shown {
		if host.Disconnected {
			disconnected = append(disconnected, host)
		} else {
			active = append(active, host)
		}
	}

	data["Discovery"], data["Discovered"], data["Ignored"] = true, active, ignored
	data["Disconnected"] = disconnected
}

// discoveredDevice is the add form prefilled with the discovered device with this MAC, or an
// empty form if it has expired.
func (web *Web) discoveredDevice(mac string) deviceInput {
	if web.discover == nil {
		return deviceInput{}
	}

	for _, host := range web.discover.RecentHosts() {
		if host.MAC == mac {
			return deviceInput{Name: store.SuggestName(host.Name), Target: host.MAC, Private: host.Random}
		}
	}

	return deviceInput{}
}

func (web *Web) discoveredForget(writer http.ResponseWriter, req *http.Request) {
	if web.discover == nil {
		http.NotFound(writer, req)
		return
	}

	mac, err := store.NormalizeMAC(req.PathValue("mac"))
	if err != nil {
		web.renderAdd(writer, http.StatusBadRequest, err.Error(), "", deviceInput{})
		return
	}

	web.discover.Forget(mac)
	http.Redirect(writer, req, addPage, http.StatusSeeOther)
}

func (web *Web) discoveredIgnore(writer http.ResponseWriter, req *http.Request) {
	mac, err := store.NormalizeMAC(req.PathValue("mac"))
	if err != nil {
		web.renderAdd(writer, http.StatusBadRequest, err.Error(), "", deviceInput{})
		return
	}

	err = web.store.Update(func(state *store.State) error {
		if !slices.Contains(state.Ignored, mac) {
			state.Ignored = append(state.Ignored, mac)
		}

		return nil
	})
	if err != nil {
		web.renderAdd(writer, http.StatusInternalServerError, err.Error(), "", deviceInput{})
		return
	}

	http.Redirect(writer, req, addPage, http.StatusSeeOther)
}

func (web *Web) discoveredUnignore(writer http.ResponseWriter, req *http.Request) {
	mac, _ := store.NormalizeMAC(req.PathValue("mac")) // "" matches nothing

	err := web.store.Update(func(state *store.State) error {
		state.Ignored = slices.DeleteFunc(state.Ignored, func(old string) bool { return old == mac })
		return nil
	})
	if err != nil {
		web.renderAdd(writer, http.StatusInternalServerError, err.Error(), "", deviceInput{})
		return
	}

	http.Redirect(writer, req, addPage, http.StatusSeeOther)
}
