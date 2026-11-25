package roadmap

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// docs/roadmap.md's table is generated from features.json; this keeps them
// from drifting apart.
func TestRoadmapTableMatchesCatalog(t *testing.T) {
	features, err := Search("")
	if err != nil {
		t.Fatal(err)
	}
	if len(features) != 74 {
		t.Fatalf("the catalog has %d features, want 74", len(features))
	}
	want := make([]string, len(features))
	for i, f := range features {
		if f.Status != "planned" && f.Status != "implemented" {
			t.Errorf("feature %d: status %q", f.ID, f.Status)
		}
		want[i] = fmt.Sprintf("| %d | %s | %s | %s | %s |", f.ID, f.Name, f.Delivery, f.Status, f.Description)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "roadmap.md"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(line, "| ") && !strings.HasPrefix(line, "| ID |") && !strings.HasPrefix(line, "| --- |") {
			got = append(got, line)
		}
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("docs/roadmap.md's table differs from features.json; replace its rows with:\n%s", strings.Join(want, "\n"))
	}
}
