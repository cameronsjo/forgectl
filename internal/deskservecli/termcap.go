// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package deskservecli

import "github.com/cameronsjo/forgectl/internal/termsafe"

const textMaxRunes = 1280

func safeText(s string) string {
	return termsafe.SafeLineMax(s, textMaxRunes)
}
