package selfupdate

import "os"

// rename is os.Rename. reconcile-checks retries it while Windows Defender
// holds a freshly written executable open; this program runs only on Linux,
// where an open file never stops a rename, so the retry was left behind with
// the rest of the Windows code.
func rename(from, to string) error { return os.Rename(from, to) }
