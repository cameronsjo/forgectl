// Package attention is the per-machine attention queue behind `forgectl
// attention`: `attention list` merges the desk's waiting items, the
// operator's open desk asks and the chief-of-staff sweep into one queue, ordered by what a delay costs.
package attention

import "github.com/cameronsjo/forgectl/internal/termsafe"

// MaxText is the most runes kept of one row's text.
const MaxText = 200

// Clean makes untrusted text one plain line via termsafe.CleanLineMax.
func Clean(s string, maxRunes int) string {
	return termsafe.CleanLineMax(s, maxRunes)
}
