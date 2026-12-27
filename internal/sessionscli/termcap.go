// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package sessionscli

import "github.com/cameronsjo/forgectl/internal/termsafe"

const (
	labelMaxRunes   = 64
	titleMaxRunes   = 256
	snippetMaxRunes = 320
	textMaxRunes    = 1280
)

func safeLabel(s string) string {
	return termsafe.SafeLineMax(s, labelMaxRunes)
}

func safeTitle(s string) string {
	return termsafe.SafeLineMax(s, titleMaxRunes)
}

func safeSnippet(s string) string {
	return termsafe.SafeLineMax(s, snippetMaxRunes)
}

func safeText(s string) string {
	return termsafe.SafeLineMax(s, textMaxRunes)
}

func safePath(s string) string {
	return termsafe.QuotePathMax(s, termsafe.PathEchoMaxRunes)
}
