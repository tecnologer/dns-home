package web

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tecnologer/dns-home/internal/i18n"
	"github.com/tecnologer/dns-home/internal/resolver"
	"github.com/tecnologer/dns-home/internal/store"
)

const (
	speedEvery     = 15 * time.Second // at most one real test this often, for everyone
	speedShownFor  = 5 * time.Minute  // results older than this aren't shown
	speedJustNow   = 10 * time.Second
	maxSpeedMillis = 9999
	noResponse     = "x"
	partialMark    = "~"
	halves         = 2
)

// speedTest keeps Test speed from running more than once per speedEvery for the same servers.
// It holds only the last encoded result: the results themselves travel in the page's query.
// ponytail: a request that arrives during a test waits for it, then gets its result.
// ponytail: new custom servers re-measure the presets too; measure only those if that's slow.
type speedTest struct {
	mu   sync.Mutex
	at   time.Time
	key  string // the custom servers the last result covers
	last string
}

// run returns the last result while it's under speedEvery old and covers the same custom
// servers (key), else runs measure.
func (speed *speedTest) run(ctx context.Context, now time.Time, key string, measure func(context.Context) string) (string, time.Time) {
	speed.mu.Lock()
	defer speed.mu.Unlock()

	if speed.last != "" && speed.key == key && now.Sub(speed.at) < speedEvery {
		return speed.last, speed.at
	}

	speed.last, speed.at, speed.key = measure(ctx), now, key

	return speed.last, speed.at
}

// speedTargets lists the providers to test and their addresses: every preset, plus Custom
// when it's marked and valid.
func speedTargets(choice dnsChoice) ([]string, map[string][]string) {
	presets := store.UpstreamPresets()
	ids := make([]string, 0, len(presets)+1)
	targets := make(map[string][]string, len(presets)+1)

	for _, preset := range presets {
		ids = append(ids, preset.ID)
		targets[preset.ID] = preset.Upstreams
	}

	if choice.Provider == customID {
		custom, err := choice.upstreams()
		if err == nil {
			ids = append(ids, customID)
			targets[customID] = custom
		}
	}

	return ids, targets
}

// encodeSpeed turns measured samples into the speed query value: "quad9.43,adguard.x,custom.40~",
// with ~ when some lookups went unanswered.
func encodeSpeed(ids []string, targets map[string][]string, samples map[string][]time.Duration) string {
	tokens := make([]string, 0, len(ids))

	for _, provider := range ids {
		all := make([][]time.Duration, 0, len(targets[provider]))
		for _, addr := range targets[provider] {
			all = append(all, samples[addr])
		}

		median, answered := providerMedian(all...)
		if !answered {
			tokens = append(tokens, provider+"."+noResponse)
			continue
		}

		token := fmt.Sprintf("%s.%d", provider, min(median.Milliseconds(), maxSpeedMillis))
		if len(slices.Concat(all...)) < resolver.LookupsPerAddr*len(targets[provider]) {
			token += partialMark
		}

		tokens = append(tokens, token)
	}

	return strings.Join(tokens, ",")
}

// providerMedian is the median of all of a provider's samples, from all its addresses.
func providerMedian(samples ...[]time.Duration) (time.Duration, bool) {
	all := slices.Concat(samples...)
	if len(all) == 0 {
		return 0, false
	}

	slices.Sort(all)

	mid := len(all) / halves
	if len(all)%halves == 0 {
		return (all[mid-1] + all[mid]) / halves, true
	}

	return all[mid], true
}

// speedResult is one provider's figure on the DNS provider step.
type speedResult struct {
	Millis   int
	Answered bool
	Partial  bool // some lookups went unanswered
	Fastest  bool
}

// parseSpeed reads the speed query value. It keeps only known providers with a whole number
// of ms in range, or x; anything else is ignored. It marks the fastest, ties included.
func parseSpeed(raw string) map[string]speedResult {
	results := map[string]speedResult{}

	for token := range strings.SplitSeq(raw, ",") {
		provider, value, found := strings.Cut(token, ".")
		if !found || !knownProvider(provider) {
			continue
		}

		if result, ok := parseSpeedValue(value); ok {
			results[provider] = result
		}
	}

	markFastest(results)

	return results
}

func parseSpeedValue(value string) (speedResult, bool) {
	if value == noResponse {
		return speedResult{}, true
	}

	digits, partial := strings.CutSuffix(value, partialMark)

	millis, err := strconv.Atoi(digits)
	if err != nil || millis < 0 || millis > maxSpeedMillis || strings.ContainsAny(digits, "+-") {
		return speedResult{}, false
	}

	return speedResult{Millis: millis, Answered: true, Partial: partial}, true
}

func markFastest(results map[string]speedResult) {
	fastest := -1

	for _, result := range results {
		if result.Answered && (fastest < 0 || result.Millis < fastest) {
			fastest = result.Millis
		}
	}

	for provider, result := range results {
		result.Fastest = result.Answered && result.Millis == fastest
		results[provider] = result
	}
}

func knownProvider(id string) bool {
	return id == customID || slices.ContainsFunc(store.UpstreamPresets(), func(preset store.UpstreamPreset) bool {
		return preset.ID == id
	})
}

// shownSpeed returns the results in query and how long ago they were measured, or "" when
// there are none worth showing.
func shownSpeed(query url.Values, now time.Time) (map[string]speedResult, string) {
	age, fresh := speedAge(now, query.Get("at"))
	if !fresh {
		return nil, ""
	}

	results := parseSpeed(query.Get("speed"))
	if len(results) == 0 {
		return nil, ""
	}

	return results, age
}

func anyAnswered(results map[string]speedResult) bool {
	for _, result := range results {
		if result.Answered {
			return true
		}
	}

	return false
}

func speedOf(results map[string]speedResult, id string) *speedResult {
	result, found := results[id]
	if !found {
		return nil
	}

	return &result
}

// speedAge says how long ago a test ran, from the at query value (Unix seconds), while its
// results are still worth showing.
func speedAge(now time.Time, raw string) (string, bool) {
	unix, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return "", false
	}

	age := now.Sub(time.Unix(unix, 0))

	switch {
	case age < -speedJustNow || age > speedShownFor:
		return "", false
	case age < speedJustNow:
		return i18n.T("just now"), true
	case age < time.Minute:
		return fmt.Sprintf(i18n.T("%d s ago"), int(age.Seconds())), true
	default:
		return fmt.Sprintf(i18n.T("%d min ago"), int(age.Minutes())), true
	}
}
