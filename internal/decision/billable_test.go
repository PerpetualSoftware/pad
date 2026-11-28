package decision

import "testing"

func TestBillable(t *testing.T) {
	for _, tc := range []struct {
		provider string
		want     bool
	}{
		{ProviderTypesafe, true}, {ProviderNone, false}, {"", false}, {"fake", false},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			if got := Billable(tc.provider); got != tc.want {
				t.Errorf("Billable(%q) = %v, want %v", tc.provider, got, tc.want)
			}
		})
	}
}
