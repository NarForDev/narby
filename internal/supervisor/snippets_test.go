package supervisor

import (
	"strings"
	"testing"

	"github.com/NarForDev/narby/internal/codex/codextest"
	"github.com/NarForDev/narby/internal/store"
)

func TestSnippetsOverIPC(t *testing.T) {
	dir := stateDir(t)
	serveWithCodex(t, dir, codextest.Command(t, codextest.Options{}))
	var sn store.Snippet
	must(t, call(t, dir, "snippet.add", snippetParams{Name: "review", Body: "Review {{file}}"}, &sn))
	if sn.Name != "review" || sn.Body != "Review {{file}}" {
		t.Fatalf("added: %+v", sn)
	}
	for name, p := range map[string]snippetParams{
		"bad name":   {Name: "-x", Body: "b"},
		"blank body": {Name: "x", Body: " \n"},
		"long body":  {Name: "x", Body: strings.Repeat("x", maxPrompt+1)},
	} {
		if err := call(t, dir, "snippet.add", p, nil); errCode(err) != "bad_request" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := call(t, dir, "snippet.add", snippetParams{Name: "review", Body: "b"}, nil); errCode(err) != "conflict" {
		t.Fatalf("duplicate: %v", err)
	}
	var list []store.Snippet
	must(t, call(t, dir, "snippet.list", snippetParams{Query: "FILE"}, &list))
	if len(list) != 1 {
		t.Fatalf("list: %+v", list)
	}
	must(t, call(t, dir, "snippet.show", snippetParams{Name: "review"}, &sn))
	must(t, call(t, dir, "snippet.remove", snippetParams{Name: "review"}, &sn))
	for _, method := range []string{"snippet.show", "snippet.remove"} {
		if err := call(t, dir, method, snippetParams{Name: "review"}, nil); errCode(err) != "not_found" {
			t.Errorf("%s after removal: %v", method, err)
		}
	}
}
