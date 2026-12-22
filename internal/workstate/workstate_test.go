package workstate

import "testing"

func TestNeedsOperator(t *testing.T) {
	cases := map[Work]bool{
		{Status: Blocked, On: Operator}:        true,
		{Status: Delivered, On: Operator}:      true,
		{Status: Stalled}:                      true,
		{Status: Delivered, On: ChiefOfStaff}:  false,
		{Status: Blocked, On: System}:          false,
		{Status: Working}:                      false,
		{Status: Resolved, Evidence: "exit 0"}: false,
	}
	for w, want := range cases {
		if got := w.NeedsOperator(); got != want {
			t.Errorf("%+v.NeedsOperator() = %v, want %v", w, got, want)
		}
	}
}
