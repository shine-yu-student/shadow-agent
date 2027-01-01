// Package diagnostic contains the only data a GTK self-check can disclose.
// The fixed order is write, read, version, cleanup. There are no string fields.
package diagnostic

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	Write = iota
	Read
	Version
	Cleanup
)
const (
	Failed  = -1
	Skipped = 0
	Passed  = 1
)

type Receipt struct {
	State [4]int `json:"state"`
	MS    [4]int `json:"ms"`
}

func (r *Receipt) Record(i int, start time.Time, err error) {
	r.MS[i] = min(30000, max(0, int(time.Since(start).Round(time.Millisecond).Milliseconds())))
	r.State[i] = Passed
	if err != nil {
		r.State[i] = Failed
	}
}
func (r Receipt) OK() bool { return r.State == [4]int{1, 1, 1, 1} }
func (r Receipt) Valid() bool {
	for i, s := range r.State {
		if s < Failed || s > Passed || r.MS[i] < 0 || r.MS[i] > 30000 || s == Skipped && r.MS[i] != 0 {
			return false
		}
		if i < Cleanup && ((i == 0 || r.State[i-1] == Passed) != (s != Skipped)) {
			return false
		}
	}
	return r.State[Cleanup] != Skipped || r.State[Write] == Failed
}
func vector(a [4]int) string {
	return fmt.Sprintf("%d,%d,%d,%d", a[0], a[1], a[2], a[3])
}
func (r Receipt) Payload(host, ticket string, seq int, nonce string) []byte {
	return []byte(strings.Join([]string{"shadow-gtk-selfcheck/v1", host, ticket, strconv.Itoa(seq), nonce, vector(r.State), vector(r.MS)}, "\n"))
}
