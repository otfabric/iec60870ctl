// SPDX-License-Identifier: MIT

package errs

// Info is the structured error object of the JSON output: the fatal error envelope and the
// per-row failures of every tool.
type Info struct {
	Kind    string `json:"kind"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// Recovery is the recovery state of a redundancy group, from an error that is a
	// [RecoveryError]; omitted for every other error.
	Recovery string `json:"recovery,omitempty"`
}

// RecoveryError is an error that carries the recovery state of a redundancy group: iec104ctl
// client monitor --standby-url --no-reconnect when no connection of the group is left
// ("takeover", "authenticating", "connecting", "waiting", "stopped", "not-needed").
type RecoveryError interface {
	error
	Recovery() string
}

// Envelope is the top-level JSON shape of a fatal error (--format json).
type Envelope struct {
	Error Info `json:"error"`
}

// Message returns the message of an embedded error pointer, or "" for nil.
func Message(e *Info) string {
	if e == nil {
		return ""
	}
	return e.Message
}
