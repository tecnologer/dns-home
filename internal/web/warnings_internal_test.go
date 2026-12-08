package web

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDomainWarning(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		domain string
		want   string // a part of the warning
	}{
		{
			name:   "local",
			domain: "local",
			want:   ".local is used by Apple devices",
		},
		{
			name:   "printer_local",
			domain: "printer.local",
			want:   ".local is used by Apple devices",
		},
		{
			name:   "example_com",
			domain: "example.com",
			want:   "example.com is a real internet domain",
		},
		{
			name:   "dev",
			domain: "dev",
			want:   "dev is a real internet domain",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			assert.Contains(t, domainWarning(test.domain), test.want)
		})
	}
}

func TestDomainWarningNone(t *testing.T) {
	t.Parallel()

	for _, domain := range []string{"home.arpa", "lab.home.arpa", "lan", "home", "internal", "corp"} {
		assert.Empty(t, domainWarning(domain), domain)
	}
}
