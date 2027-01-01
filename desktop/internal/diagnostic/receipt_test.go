package diagnostic

import "testing"

func TestStateAndTiming(t *testing.T) {
	cases := []struct {
		r     Receipt
		valid bool
	}{
		{Receipt{State: [4]int{1, 1, 1, 1}}, true},
		{Receipt{State: [4]int{-1, 0, 0, 0}}, true},
		{Receipt{State: [4]int{1, -1, 0, 1}}, true},
		{Receipt{State: [4]int{1, 1, 1, -1}}, true},
		{Receipt{State: [4]int{1, 1, -1, 1}}, true},
		{Receipt{State: [4]int{1, 1, 0, 1}}, false},
		{Receipt{State: [4]int{-1, 1, 1, 1}}, false},
		{Receipt{State: [4]int{1, 1, 1, 0}}, false},
		{Receipt{State: [4]int{1, -1, 0, 1}, MS: [4]int{2, 4, 112, 1}}, false},
		{Receipt{State: [4]int{1, 1, 1, 1}, MS: [4]int{30001, 2, 1, 0}}, false},
		{Receipt{}, false},
	}
	for _, c := range cases {
		if c.r.Valid() != c.valid {
			t.Fatal(c.r)
		}
	}
}
