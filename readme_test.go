package main

import (
	"os"
	"strings"
	"testing"
)

// A Nix example of the README must work when it is copied: its first line
// names each argument that it uses.
func TestReadmeNixExamplesDeclareTheirArguments(t *testing.T) {
	data, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.Split(string(data), "```nix\n")[1:]
	if len(blocks) == 0 {
		t.Fatalf("only %d examples found", len(blocks))
	}
	for number, block := range blocks {
		code, _, _ := strings.Cut(block, "\n```")
		header, body, _ := strings.Cut(code, "\n")
		for argument, use := range map[string]string{"config": "config.", "pkgs": "pkgs.", "inputs": "inputs."} {
			// The flake example declares its inputs itself.
			if strings.Contains(body, use) && !strings.Contains(header, argument) && !strings.Contains(code, "outputs =") {
				t.Errorf("example %d uses %q without the argument %q", number+1, use, argument)
			}
		}
	}
}
