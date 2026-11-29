// Package health answers /healthz: whether this program is up, and which
// version it is.
//
// Self-update's probation and a person at the machine both read it
// (docs/08-install-update-and-releases.md, docs/09-ci-and-operations.md).
// reconcile-checks, where this came from, also re-checks its database schema
// here; agent-boot has no database, so the answer is simply that the process
// is serving.
package health

import "net/http"

// Handler answers 200 with "ok <version>".
func Handler(version string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte("ok " + version + "\n"))
	}
}
