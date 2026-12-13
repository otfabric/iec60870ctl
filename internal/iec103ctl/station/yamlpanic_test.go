// SPDX-License-Identifier: MIT

package station

import "testing"

// A model that makes gopkg.in/yaml.v3 v3.0.1 panic (a merge key next to a
// key that is a sequence) is refused with an error; it crashed the server
// before (found by FuzzModel of iec102ctl, CI 2026-12-13).
func TestParseRefusesWhatPanicsTheYAMLDecoder(t *testing.T) {
	for _, in := range []string{"<<: {}\n[a]: 1\n", "{[]: 0, <<: {}}"} {
		if _, err := Parse([]byte(in), false); err == nil {
			t.Errorf("%q: no error", in)
		}
	}
}
