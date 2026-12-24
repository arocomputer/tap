package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/arocomputer/tap/internal/registry"
)

// TestIntroduceStaysSmall pins that the text every session loads names what it can and counts
// the rest, however many services there are and however long their descriptions.
func TestIntroduceStaysSmall(t *testing.T) {
	services := []registry.Service{{Server: "broken", Error: "its definition is wrong"}}
	for i := range 200 {
		services = append(services, registry.Service{Server: fmt.Sprintf("service-%d", i), About: strings.Repeat("words\n", 100)})
	}
	instructions, names := introduce(services)
	if len(instructions) > 2048 || len(names) > 400 {
		t.Fatalf("%d and %d bytes", len(instructions), len(names))
	}
	for _, want := range []string{"- service-0: words words", "- also service-", " more; search with no arguments", "find the tool with search"} {
		if !strings.Contains(instructions, want) {
			t.Fatalf("%q is not in %s", want, instructions)
		}
	}
	if strings.Contains(instructions+names, "broken") || !strings.Contains(names, "service-0, service-1") || !strings.HasSuffix(names, " more") {
		t.Fatal(names)
	}
}
