package notes

import (
	"os"
	"syscall"
)

func adminOwner(st os.FileInfo) bool {
	info, ok := st.Sys().(*syscall.Stat_t)
	return ok && info.Uid == 0
}
