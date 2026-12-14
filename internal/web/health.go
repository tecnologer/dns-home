package web

import (
	"fmt"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/resolver"
)

const (
	hoursAsDays = 48 // up to this many hours, the age is shown in hours
	hoursPerDay = 24
	wholeShare  = 100 // percent
)

// health is the DNS health card in Settings: a few numbers a person can read.
type health struct {
	resolver.Stats

	Age string
}

// healthFor returns the card for stats, taken now.
func healthFor(stats resolver.Stats, now time.Time) *health {
	return &health{Stats: stats, Age: ago(now.Sub(stats.Since))}
}

func (card *health) FromPiShare() string { return percent(card.FromPi, card.External) }

// HedgedShare is how often a lookup also asked a second upstream.
func (card *health) HedgedShare() string { return percent(card.Hedged, card.Lookups) }

func (card *health) Rows() []upstreamRow {
	rows := make([]upstreamRow, 0, len(card.Upstreams))
	for _, upstream := range card.Upstreams {
		rows = append(rows, upstreamRow{upstream})
	}

	return rows
}

type upstreamRow struct {
	resolver.UpstreamStats
}

// Name is the address, without the port when it's the usual 53.
func (row upstreamRow) Name() string {
	return hosts([]string{row.Addr})
}

func (row upstreamRow) Latency() string {
	if row.Answered == 0 {
		return "—"
	}

	return fmt.Sprintf("%d ms", row.Typical.Milliseconds())
}

func ago(age time.Duration) string {
	switch {
	case age < time.Minute:
		return i18n.T("less than a minute ago")
	case age < time.Hour:
		return fmt.Sprintf(i18n.T("%d min ago"), int(age.Minutes()))
	case age <= hoursAsDays*time.Hour:
		return fmt.Sprintf(i18n.T("%d h ago"), int(age.Hours()))
	default:
		return fmt.Sprintf(i18n.T("%d days ago"), int(age.Hours())/hoursPerDay)
	}
}

func percent(part, whole uint64) string {
	if whole == 0 {
		return "—"
	}

	return fmt.Sprintf("%.0f%%", float64(part)*wholeShare/float64(whole))
}
