package i18n

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

//nolint:paralleltest // Changes the process-wide language.
func TestSelect(t *testing.T) {
	t.Cleanup(func() { Select("en") })

	tests := []struct {
		name, code, want string
	}{
		{"missing_preference", "", "en"},
		{"unsupported_language", "unknown", "en"},
		{"spanish", "es", "es"},
		{"english", "en", "en"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			Select(test.code)
			require.Equal(t, test.want, Language())
			require.Equal(t, "missing key", T("missing key"))

			if test.want == "es" {
				assert.NotEqual(t, "dns-home starting", T("dns-home starting"))
				assert.NotEqual(t, "domain is required", MessageError("domain is required").Error())
			}
		})
	}
}

func TestCatalogs(t *testing.T) {
	t.Parallel()

	placeholders := regexp.MustCompile(`%.|\{time\}`)

	for code, lang := range catalogs {
		require.NotEmpty(t, lang.Name, code)

		for key, text := range lang.Messages {
			require.NotEmpty(t, text, key)
			assert.Equal(t, placeholders.FindAllString(key, -1), placeholders.FindAllString(text, -1), "%s: %s", code, key)
		}
	}
}
