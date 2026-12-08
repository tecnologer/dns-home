package web

import (
	"cmp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// TestWebSetupKeyboard checks each step works from the keyboard alone: focus starts on the
// step's main control, and Enter submits the step's main button.
func TestWebSetupKeyboard(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		path      string
		wantFocus string
		form      string // the action of the form Enter submits
		wantEnter string
	}{
		{
			name:      "mode",
			path:      "/setup/mode",
			wantFocus: "Use Express",
			form:      "/setup/express",
			wantEnter: "Use Express",
		},
		{
			name:      "domain",
			path:      "/setup/domain",
			wantFocus: "input domain",
			wantEnter: "Continue",
		},
		{
			name:      "upstreams_preset",
			path:      "/setup/upstreams?domain=lan&provider=google",
			wantFocus: "input provider=google",
			wantEnter: "Continue",
		},
		{
			name:      "upstreams_custom",
			path:      "/setup/upstreams?domain=lan&provider=custom&custom_upstreams=192.168.0.1",
			wantFocus: "input provider=custom",
			wantEnter: "Continue",
		},
		{
			name:      "review",
			path:      "/setup/review?domain=lan&provider=quad9",
			wantFocus: "Save settings",
			wantEnter: "Save settings",
		},
		{
			name:      "device",
			path:      "/setup/device",
			wantFocus: "Add my first device",
			form:      "/setup/finish",
			wantEnter: "Add my first device",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			web := startWeb(t)
			web.createAdmin()

			doc := web.parsePage(test.path)
			assert.Equal(t, []string{test.wantFocus}, autofocused(doc), "exactly one control has focus on load")
			assert.Equal(t, test.wantEnter, enterButton(t, doc, cmp.Or(test.form, strings.Split(test.path, "?")[0])))
		})
	}
}

// TestWebSetupTabOrder checks Tab meets the action buttons in the order they're shown, left
// to right.
func TestWebSetupTabOrder(t *testing.T) {
	t.Parallel()

	web := startWeb(t)
	web.createAdmin()

	for path, want := range map[string][]string{
		"/setup/domain":               {"Use home.arpa", "Continue"},
		"/setup/upstreams?domain=lan": {"Use Quad9", "Continue"},
	} {
		assert.Equal(t, want, actionButtons(web.parsePage(path)), path)
	}
}

func (web *webClient) parsePage(path string) *html.Node {
	web.t.Helper()

	_, body := web.get(path)
	doc, err := html.Parse(strings.NewReader(body))
	require.NoError(web.t, err)

	return doc
}

// autofocused describes every element with autofocus: a button by its text, an input by
// its name (and value, for a radio).
func autofocused(doc *html.Node) []string {
	var found []string

	for node := range doc.Descendants() {
		if node.Type == html.ElementNode && hasAttr(node, "autofocus") {
			found = append(found, describe(node))
		}
	}

	return found
}

// enterButton returns the text of the button Enter submits in the form with this action:
// its first submit button in tree order, counting buttons outside it that name it with form=
// and leaving out buttons inside it that name another form.
func enterButton(t *testing.T, doc *html.Node, action string) string {
	t.Helper()

	for form := range doc.Descendants() {
		if form.DataAtom != atom.Form || attr(form, "action") != action {
			continue
		}

		for node := range doc.Descendants() {
			if node.DataAtom == atom.Button && attr(node, "type") != "button" && formOwner(doc, node) == form {
				return describe(node)
			}
		}
	}

	require.FailNow(t, "no submit button for "+action)

	return ""
}

// actionButtons lists the buttons in the step's .form-actions row, in tree order.
func actionButtons(doc *html.Node) []string {
	var buttons []string

	for node := range doc.Descendants() {
		if strings.Contains(attr(node, "class"), "form-actions") {
			for button := range node.Descendants() {
				if button.DataAtom == atom.Button {
					buttons = append(buttons, describe(button))
				}
			}
		}
	}

	return buttons
}

func formOwner(doc, node *html.Node) *html.Node {
	if id := attr(node, "form"); id != "" {
		for form := range doc.Descendants() {
			if form.DataAtom == atom.Form && attr(form, "id") == id {
				return form
			}
		}

		return nil
	}

	for parent := node.Parent; parent != nil; parent = parent.Parent {
		if parent.DataAtom == atom.Form {
			return parent
		}
	}

	return nil
}

func describe(node *html.Node) string {
	if node.DataAtom == atom.Input {
		if attr(node, "type") == "radio" {
			return "input " + attr(node, "name") + "=" + attr(node, "value")
		}

		return "input " + attr(node, "name")
	}

	var text strings.Builder

	for child := range node.Descendants() {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	}

	return strings.TrimSpace(text.String())
}

func attr(node *html.Node, key string) string {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return attribute.Val
		}
	}

	return ""
}

func hasAttr(node *html.Node, key string) bool {
	for _, attribute := range node.Attr {
		if attribute.Key == key {
			return true
		}
	}

	return false
}
