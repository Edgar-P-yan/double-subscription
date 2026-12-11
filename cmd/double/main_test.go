package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadExitSpecs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exits.json")
	for _, tc := range []struct {
		name, data string
		valid      bool
	}{
		{"one exit", `{"exits":[{"slug":"home-socks","name":"Home SOCKS","file":"/run/secrets/exit.json"}]}`, true},
		{"inline exit", `{"exits":[{"slug":"home-socks","name":"Home SOCKS","outbound":{"tag":"exit","protocol":"socks","settings":{"servers":[{"address":"203.0.113.10","port":1080}]}}}]}`, true},
		{"no configured exits", `{"exits":[]}`, true},
		{"missing exits", `{}`, false},
		{"duplicate", `{"exits":[{"slug":"home","name":"Home","file":"/a"},{"slug":"home","name":"Other","file":"/b"}]}`, false},
		{"ambiguous exit source", `{"exits":[{"slug":"home","name":"Home","file":"/a","outbound":{}}]}`, false},
		{"relative file", `{"exits":[{"slug":"home","name":"Home","file":"./exit.json"}]}`, false},
		{"route delimiter", `{"exits":[{"slug":"home/other","name":"Home","file":"/a"}]}`, false},
		{"control in name", `{"exits":[{"slug":"home","name":"Home\nSOCKS","file":"/a"}]}`, false},
		{"unknown field", `{"exits":[],"allow_anyone":false}`, false},
		{"trailing document", `{"exits":[]} {}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(tc.data), 0600); err != nil {
				t.Fatal(err)
			}
			specs, err := readExitSpecs(path)
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, error=%v", tc.valid, err)
			}
			if tc.name == "inline exit" {
				if _, err := loadExitSpec(specs[0]); err != nil {
					t.Fatalf("inline exit failed validation: %v", err)
				}
			}
		})
	}
	if err := os.WriteFile(path, []byte(`{"exits":[]}`+strings.Repeat(" ", 65537)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := readExitSpecs(path); err == nil {
		t.Fatal("oversized manifest accepted")
	}
}
