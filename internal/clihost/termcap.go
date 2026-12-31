// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package clihost

import "github.com/cameronsjo/forgectl/internal/termsafe"

const (
	LabelMaxRunes   = 64
	TitleMaxRunes   = 256
	SnippetMaxRunes = 320
	TextMaxRunes    = 1280
)

// SafeLabel renders a short identifier or label as a single terminal-safe line.
func SafeLabel(s string) string {
	return termsafe.SafeLineMax(s, LabelMaxRunes)
}

// SafeTitle renders a title as a single terminal-safe line.
func SafeTitle(s string) string {
	return termsafe.SafeLineMax(s, TitleMaxRunes)
}

// SafeSnippet renders a search/preview snippet as a single terminal-safe line.
func SafeSnippet(s string) string {
	return termsafe.SafeLineMax(s, SnippetMaxRunes)
}

// SafeText renders general diagnostic prose as a single terminal-safe line.
func SafeText(s string) string {
	return termsafe.SafeLineMax(s, TextMaxRunes)
}

// SafeColumnPath renders a tabular path column safely without quotes unless required.
func SafeColumnPath(s string) string {
	return termsafe.SafePathMax(s, termsafe.PathEchoMaxRunes)
}

// SafePath renders a quoted, bounded filesystem path for terminal output.
func SafePath(s string) string {
	return termsafe.QuotePathMax(s, termsafe.PathEchoMaxRunes)
}
