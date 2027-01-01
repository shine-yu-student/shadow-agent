package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"shadow.local/agent/internal/desk"
)

// A suggestion is only a document. Neither its contents nor an import decision
// are executable actions. Never route it to adminGrant.run.
type Proposal struct {
	Line    string
	Preview string
}
type ProposalReview func(context.Context, string, Proposal) bool
type proposalKey struct{}

func WithProposals(ctx context.Context, preview ProposalReview) context.Context {
	return context.WithValue(ctx, proposalKey{}, preview)
}

var systemName = regexp.MustCompile("^/usr/bin/[A-Za-z0-9_+][A-Za-z0-9_.+-]*$")

func ParseProposal(text string) (Proposal, bool) {
	var parts []json.RawMessage
	if len(text) > 4096 || !utf8.ValidString(text) || json.Unmarshal([]byte(text), &parts) != nil || len(parts) < 1 || len(parts) > 64 {
		return Proposal{}, false
	}
	args := make([]string, len(parts))
	var line, preview strings.Builder
	for i, raw := range parts {
		if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &args[i]) != nil {
			return Proposal{}, false
		}
		arg := args[i]
		for _, r := range arg {
			if !unicode.IsPrint(r) || r == utf8.RuneError {
				return Proposal{}, false
			}
		}
		if i == 0 {
			if !systemName.MatchString(arg) {
				return Proposal{}, false
			}
			line.WriteString(arg)
			preview.WriteString("程序   " + arg)
		} else {
			// desk.Parse uses literal quotes and concatenation, not shell escapes.
			line.WriteString(" '" + strings.ReplaceAll(arg, "'", "'\"'\"'") + "'")
			fmt.Fprintf(&preview, "\n参数 %02d   %s", i, strconv.Quote(arg))
		}
	}
	round, err := desk.Parse(line.String())
	if err != nil || !slices.Equal(round, args) {
		return Proposal{}, false
	}
	return Proposal{line.String(), preview.String()}, true
}

func (d *adminSession) reviewProposal(ctx context.Context, cancel context.CancelFunc, done chan struct{}, id string, p Proposal) {
	defer close(done)
	defer cancel()
	state := "declined"
	if d.preview(ctx, id, p) {
		state = "imported"
	} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		state = "expired"
	} else if ctx.Err() != nil {
		state = "cancelled"
	}
	d.finish(id, "本机命令草稿", adminResult{State: state})
}
