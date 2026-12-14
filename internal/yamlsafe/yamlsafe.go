// SPDX-License-Identifier: MIT

// Package yamlsafe decodes YAML without letting a panic of the decoder end
// the program.
//
// gopkg.in/yaml.v3 v3.0.1 panics with a runtime error, which it does not turn
// into an error itself, on some malformed documents: a mapping with a merge
// key (<<) and a key that is a sequence or a mapping ("{<<: {}, [a]: 1}")
// hashes the unhashable key. A station model is a file the user gives the
// server, so such a document must be refused, not crash it.
package yamlsafe

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

// Decode is dec.Decode(v), with a panic of the decoder returned as an error.
func Decode(dec *yaml.Decoder, v any) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("invalid YAML: %v", r)
		}
	}()
	return dec.Decode(v)
}
