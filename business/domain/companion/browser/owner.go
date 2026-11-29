package browser

import (
	"os"
	"syscall"
)

// owner is the user ID that owns path, or -1.
func owner(path string) int {
	info, err := os.Stat(path)
	if err != nil {
		return -1
	}

	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return -1
	}

	return int(st.Uid)
}
