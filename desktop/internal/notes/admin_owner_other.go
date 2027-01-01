//go:build !linux

package notes

import "os"

func adminOwner(os.FileInfo) bool { return false }
