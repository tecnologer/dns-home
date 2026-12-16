package web

import (
	"net/http"
	"net/netip"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	phoneMAC   = "72:a8:82:a3:bb:01" // a private Wi-Fi address
	plugMAC    = "00:11:22:33:44:55"
	addHeading = "<h1>Add device</h1>"
	nearbyList = `class="panel nearby"`
)

func TestWebAddPage(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.setupAdmin()

	resp, body := web.get(addPage)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, addHeading)
	assert.Contains(t, body, `action="/devices"`)
	assert.NotContains(t, body, nearbyList, "no discovery, no network list")

	_, body = web.get("/")
	assert.Contains(t, body, `href="/add"`)
	assert.NotContains(t, body, `action="/devices"`, "the device list has no add form")
}

func TestWebAddPageListsTheNetwork(t *testing.T) {
	t.Parallel()

	web := startWebDiscovering(t, testNeighbours())
	web.setupAdmin()
	web.post("/devices", url.Values{"name": {"plug"}, "target": {plugMAC}})

	_, body := web.get(addPage)
	assert.Contains(t, body, nearbyList)
	assert.Contains(t, body, `aria-label="Refresh"`)
	assert.Contains(t, body, `aria-label="Use"`)
	assert.Contains(t, body, `aria-label="Ignore"`)
	assert.Contains(t, body, `/discovered/`+phoneMAC+`/ignore`)
	assert.NotContains(t, body, `/discovered/`+plugMAC+`/ignore`, "a registered device isn't offered")
	assert.Contains(t, body, "Private address")

	_, body = web.get("/")
	assert.Contains(t, body, `<span class="count" title="1 new on your network">1`, "the Add device button says how many are waiting")
}

func TestWebAddPageDisconnected(t *testing.T) {
	t.Parallel()

	neighbours := testNeighbours()
	web := startWebDiscovering(t, neighbours)
	web.setupAdmin()

	_, body := web.get(addPage)
	assert.NotContains(t, body, "Disconnected devices")

	delete(neighbours, phoneMAC)
	web.ui.discover.Refresh(t.Context())

	_, body = web.get(addPage)
	assert.Contains(t, body, `<details class="disconnected">`)
	assert.Contains(t, body, "Disconnected devices (1)")
	assert.Contains(t, body, "192.168.0.152")
	assert.Regexp(t, `(?i)/add\?discovered=`+url.QueryEscape(phoneMAC)+"#device-name", body)

	_, body = web.get("/")
	assert.Contains(t, body, "1 new on your network")

	_, body = web.get(addPage + "?discovered=" + url.QueryEscape(phoneMAC))
	assert.Contains(t, body, `name="target" value="`+phoneMAC+`"`)

	web.post("/devices", url.Values{"name": {"phone"}, "target": {phoneMAC}})

	_, body = web.get(addPage)
	assert.NotContains(t, body, "Disconnected devices")
	assert.NotContains(t, body, phoneMAC)
}

func TestWebAddPagePrefill(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		mac         string
		wantPrefill bool
	}{
		{
			name:        "discovered_device",
			mac:         phoneMAC,
			wantPrefill: true,
		},
		{
			name: "gone_device",
			mac:  "aa:bb:cc:dd:ee:ff",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWebDiscovering(t, testNeighbours())
			web.setupAdmin()

			resp, body := web.get(addPage + "?discovered=" + url.QueryEscape(test.mac))
			require.Equal(t, http.StatusOK, resp.StatusCode)

			if test.wantPrefill {
				assert.Contains(t, body, `<input id="device-name" name="name"`)
				assert.Contains(t, body, `name="target" value="`+test.mac+`"`)
				assert.Contains(t, body, "private Wi-Fi address, which may change")
			} else {
				assert.Contains(t, body, `name="target" value=""`)
				assert.NotContains(t, body, "private Wi-Fi address, which may change")
			}
		})
	}
}

func TestWebDiscoveredScan(t *testing.T) {
	t.Parallel()

	web := startWebDiscovering(t, testNeighbours())
	web.setupAdmin()

	resp, body := web.get("/discovered")
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.Contains(t, body, `/discovered/`+phoneMAC+`/ignore`)
	assert.NotContains(t, body, "<html", "only the list, for app.js to swap in")

	plain := startWeb(t)
	plain.setupAdmin()

	resp, _ = plain.get("/discovered")
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "no discovery")
}

func TestWebDiscoveredForget(t *testing.T) {
	t.Parallel()

	neighbours := testNeighbours()
	web := startWebDiscovering(t, neighbours)
	web.setupAdmin()

	addr := neighbours[phoneMAC]
	delete(neighbours, phoneMAC)
	web.ui.discover.Refresh(t.Context())

	_, body := web.get(addPage)
	assert.Contains(t, body, "/discovered/"+phoneMAC+"/forget")
	assert.Contains(t, body, `aria-label="Forget"`)
	assert.NotContains(t, body, "/discovered/"+phoneMAC+"/ignore")
	assert.Contains(t, body, "/discovered/"+plugMAC+"/ignore")

	resp, body := web.post("/discovered/"+phoneMAC+"/forget", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	assert.NotContains(t, body, phoneMAC)
	assert.Empty(t, web.ui.store.Snapshot().Ignored)

	neighbours[phoneMAC] = addr

	web.ui.discover.Refresh(t.Context())

	_, body = web.post("/discovered/"+phoneMAC+"/forget", nil)
	assert.Contains(t, body, "/discovered/"+phoneMAC+"/ignore")

	resp, _ = web.post("/discovered/invalid/forget", nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)

	plain := startWeb(t)
	plain.setupAdmin()

	resp, _ = plain.post("/discovered/"+phoneMAC+"/forget", nil)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestWebDiscoveredIgnore(t *testing.T) {
	t.Parallel()

	web := startWebDiscovering(t, testNeighbours())
	web.setupAdmin()

	resp, body := web.post("/discovered/"+phoneMAC+"/ignore", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	assert.Equal(t, addPage, resp.Request.URL.Path)
	assert.Contains(t, body, "Ignored (1)")
	assert.Contains(t, body, `aria-label="Unhide"`)
	assert.Contains(t, body, `/discovered/`+phoneMAC+`/unignore`)
	assert.Equal(t, []string{phoneMAC}, web.ui.store.Snapshot().Ignored)

	resp, body = web.post("/discovered/"+phoneMAC+"/ignore", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	assert.Equal(t, []string{phoneMAC}, web.ui.store.Snapshot().Ignored, "ignoring twice changes nothing")

	resp, body = web.post("/discovered/"+phoneMAC+"/unignore", nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)
	assert.NotContains(t, body, "Ignored (")
	assert.Empty(t, web.ui.store.Snapshot().Ignored)

	resp, body = web.post("/discovered/not-a-mac/ignore", nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
	assert.Contains(t, body, "MAC address must have 6 bytes")
}

func testNeighbours() map[string]netip.Addr {
	return map[string]netip.Addr{
		phoneMAC: netip.MustParseAddr("192.168.0.152"),
		plugMAC:  netip.MustParseAddr("192.168.0.20"),
	}
}
