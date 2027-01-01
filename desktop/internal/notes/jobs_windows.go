package notes

import (
	"context"
	"os"
)

func singleLink(os.FileInfo) bool { return false }
func isolated(_ context.Context, _ string, _ []string, r buildReport) buildReport {
	r.Output = "仅支持 Arch Linux"
	return r
}
func previewMedia(context.Context, *Media, Action) ([]byte, error)                          { return nil, os.ErrInvalid }
func sameChangeTime(a, b os.FileInfo) bool                                                  { return false }
func runInProject(_ context.Context, _ *os.Root, _ []string, r programResult) programResult { return r }
