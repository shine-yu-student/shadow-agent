package notes

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

const maxBatch = 32
const maxBatchOutput = 8 << 20

func (a Action) batchActions() ([]Action, bool) {
	if a.Tool != "batch" || a.File != "" || a.Preset != "" || a.More || a.Offset < 0 || a.Offset > 1<<53-1 {
		return nil, false
	}
	if a.Offset > 0 {
		return nil, a.Text == "" && isHex(a.Base, 32)
	}
	if a.Base != "" || len(a.Text) > Frame || !TextOK(a.Text) {
		return nil, false
	}
	var calls []Action
	d := json.NewDecoder(strings.NewReader(a.Text))
	d.DisallowUnknownFields()
	if d.Decode(&calls) != nil || d.Decode(new(any)) != io.EOF || len(calls) == 0 || len(calls) > maxBatch {
		return nil, false
	}
	for _, call := range calls {
		if call.Tool == "process" || call.Tool == "admin" || call.Tool == "put" || call.Tool == "batch" || call.More || !call.Valid() {
			return nil, false
		}
		if call.Tool == "media" {
			if call.Preset != "frame" && call.Preset != "audio" {
				return nil, false
			}
		} else if call.Offset != 0 {
			return nil, false
		}
	}
	return calls, true
}

// Results are captured once. Continuation requests only read the signed
// response buffer and cannot cause a write or job submission to run twice.
func (s *workset) batch(ctx context.Context, a Action) Outcome {
	if a.Offset == 0 {
		s.pages = nil
		calls, ok := a.batchActions()
		if !ok {
			return fail("denied")
		}
		results := make([]Outcome, 0, len(calls))
		remaining := maxBatchOutput
		// Reserve time for the reply before the relay finishes waiting.
		budget, stop := context.WithTimeout(ctx, 18*time.Second)
		defer stop()
		for index, call := range calls {
			if ctx.Err() != nil {
				return fail("stopped")
			}
			callCtx := budget
			if call.Tool == "run" && jobPreset(call.Preset) && budget.Err() == nil {
				// Background jobs belong to the session, not this short receipt deadline.
				callCtx = ctx
			}
			out := s.one(callCtx, call)
			if out.More {
				var text strings.Builder
				rev := out.Rev
				for {
					if out.Code != "ok" || out.Rev != rev || len(out.Output) == 0 || text.Len()+len(out.Output) > remaining {
						out = fail("io_error")
						id, _ := call.split()
						if id == "" {
							id = "r1"
						}
						s.byID[id].w.abort()
						break
					}
					text.WriteString(out.Output)
					if !out.More {
						out.Output = text.String()
						if sum(out.Output) != rev {
							out = fail("conflict")
						}
						break
					}
					call.Offset = int64(text.Len())
					out = s.one(callCtx, call)
				}
			}
			remaining -= len(out.Output)
			if remaining < 0 {
				out = fail("io_error")
			}
			if s.logBatch != nil {
				s.logBatch(fmt.Sprintf("批量 %d/%d    %s    %s", index+1, len(calls), call.Label(), out.Code))
			}
			results = append(results, out)
			if out.Code != "ok" {
				break
			}
			if call.Tool == "run" && jobPreset(call.Preset) {
				var report buildReport
				if json.Unmarshal([]byte(out.Output), &report) != nil || report.State == "failed" || report.State == "stopped" {
					break
				}
			}
		}
		raw, e := json.Marshal(results)
		if e != nil {
			return fail("io_error")
		}
		body := string(raw)
		s.pages = &transfer{listing: body, rev: sum(body)}
	}
	t := s.pages
	if t == nil || a.Offset != t.offset || a.Offset > 0 && a.Base != t.rev {
		return fail("conflict")
	}
	n := min(Frame, len(t.listing))
	for n < len(t.listing) && !utf8.RuneStart(t.listing[n]) {
		n--
	}
	page := t.listing[:n]
	t.listing = t.listing[n:]
	t.offset += int64(n)
	if t.listing == "" {
		s.pages = nil
	}
	return Outcome{Code: "ok", Output: page, Rev: t.rev, More: s.pages != nil, Exit: -1}
}
