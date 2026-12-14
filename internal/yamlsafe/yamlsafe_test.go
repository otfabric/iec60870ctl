// SPDX-License-Identifier: MIT

package yamlsafe

import (
	"bytes"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type model struct {
	Name string `yaml:"name"`
}

// The documents that make yaml.v3 v3.0.1 panic are refused with an error.
func TestDecodeRefusesWhatPanicsTheDecoder(t *testing.T) {
	for _, in := range []string{"<<: {}\n[a]: 1\n", "{[]: 0, <<: {}}", "{<<: {}, {a: 1}: 1}"} {
		var m model
		dec := yaml.NewDecoder(bytes.NewReader([]byte(in)))
		dec.KnownFields(true)
		err := Decode(dec, &m)
		if err == nil || !strings.Contains(err.Error(), "invalid YAML") {
			t.Errorf("%q: error %v, want invalid YAML", in, err)
		}
	}
}

func TestDecodeDecodes(t *testing.T) {
	var m model
	if err := Decode(yaml.NewDecoder(strings.NewReader("name: x\n")), &m); err != nil || m.Name != "x" {
		t.Fatalf("got %+v, %v", m, err)
	}
	if err := Decode(yaml.NewDecoder(strings.NewReader("name: [\n")), &m); err == nil || strings.Contains(err.Error(), "invalid YAML") {
		t.Fatalf("a syntax error is the decoder's own error, got %v", err)
	}
}
