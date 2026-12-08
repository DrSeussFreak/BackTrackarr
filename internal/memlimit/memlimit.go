// Package memlimit tells heavy work (compressing backups) how much memory it
// may use. The Docker image sets GOMEMLIMIT low and many people cap the
// container at 128 MB, so the strongest settings are kept for roomy servers.
package memlimit

import "runtime/debug"

// roomy is the soft memory limit at or above which the strongest compression
// settings are used.
const roomy = 512 << 20

// Small reports whether this process runs with a small memory limit.
func Small() bool {
	return debug.SetMemoryLimit(-1) < roomy // -1 reads the limit without changing it
}
