// SPDX-License-Identifier: Apache-2.0 WITH Commons-Clause

package cli

func init() {
	jsonContractExempt["slot"] = "a bare `slot` prints its help and reports no state; `slot ls --json` reports the line"
	jsonContractExempt["slot run"] = "runs the caller's command on its own stdio; the command's output is the payload and its exit code is the outcome (`slot ls --json` reports the line)"
}
