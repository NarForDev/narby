package cli

import (
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/NarForDev/narby/internal/roadmap"
	"github.com/NarForDev/narby/internal/runtimecheck"
	"github.com/NarForDev/narby/internal/store"
	"github.com/NarForDev/narby/internal/supervisor"
)

var updateJSONFields = flag.Bool("update-json-fields", false, "rewrite testdata/json-fields.txt")

// jsonResults are the values commands write with --json.
var jsonResults = []any{
	supervisor.CheckStatus{}, supervisor.CodexLoginStart{}, supervisor.CodexStatus{}, supervisor.ProjectView{},
	supervisor.RepoConfig{}, supervisor.Status{}, supervisor.Stopped{}, supervisor.TaskDiff{}, supervisor.TaskView{},
	supervisor.TurnStart{}, supervisor.TaskSettings{}, supervisor.ProviderModels{}, store.Approval{}, store.Check{}, store.CheckRun{}, store.Event{}, store.Queued{},
	store.SearchHit{}, store.Snippet{}, roadmap.Feature{}, runtimecheck.Check{},
	store.UsageSummary{}, supervisor.ClaudeStatus{}, store.Session{}, store.ChatInfo{},
	store.Plan{}, store.Personality{}, supervisor.TaskInstructions{},
	supervisor.BranchStatus{}, supervisor.CommitResult{}, supervisor.PushPlan{}, supervisor.UpdateResult{},
	supervisor.CIStatus{}, supervisor.GitHubStatus{},
	supervisor.PRPlan{}, supervisor.PRFeedback{}, supervisor.PRReply{}, supervisor.PRFix{},
	store.Todo{}, supervisor.MergePlan{}, supervisor.StackView{}, supervisor.RestackResult{}, supervisor.RetargetPlan{},
	supervisor.WatchStatus{}, supervisor.PollResult{}, store.GitHubEvent{},
}

var snakeCase = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// TestJSONFieldNamesAreStable fails when a --json field recorded in
// testdata/json-fields.txt is renamed or removed: scripts depend on these
// names. Adding fields is compatible. After a deliberate change, regenerate with
// `go test ./internal/cli -run JSONFieldNames -update-json-fields`.
func TestJSONFieldNamesAreStable(t *testing.T) {
	current := map[string][]string{}
	var lines []string
	for _, v := range jsonResults {
		typ := reflect.TypeOf(v).String()
		keys := jsonKeys(reflect.TypeOf(v), "", map[reflect.Type]bool{})
		current[typ] = keys
		lines = append(lines, typ+": "+strings.Join(keys, " "))
		for _, key := range keys {
			if name := key[strings.LastIndex(key, ".")+1:]; !snakeCase.MatchString(name) {
				t.Errorf("%s: field %q is not snake_case", typ, key)
			}
		}
	}
	sort.Strings(lines)
	path := filepath.Join("testdata", "json-fields.txt")
	if *updateJSONFields {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	recorded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(strings.TrimSpace(strings.ReplaceAll(string(recorded), "\r\n", "\n")), "\n") {
		typ, keys, _ := strings.Cut(line, ": ")
		have, ok := current[typ]
		if !ok {
			t.Errorf("%s is recorded but no longer listed in jsonResults", typ)
			continue
		}
		for _, key := range strings.Fields(keys) {
			if !slices.Contains(have, key) {
				t.Errorf("%s: --json field %q was renamed or removed; scripts read it", typ, key)
			}
		}
	}
}

// jsonKeys lists the keys encoding/json writes for t, nested ones as a.b.
func jsonKeys(t reflect.Type, prefix string, seen map[reflect.Type]bool) []string {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || t == reflect.TypeOf(time.Time{}) || seen[t] {
		return nil
	}
	seen[t] = true
	defer delete(seen, t)
	var keys []string
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("json")
		name, _, _ := strings.Cut(tag, ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if f.Anonymous && name == "" {
			keys = append(keys, jsonKeys(f.Type, prefix, seen)...)
			continue
		}
		if name == "" {
			name = f.Name
		}
		keys = append(keys, prefix+name)
		keys = append(keys, jsonKeys(f.Type, prefix+name+".", seen)...)
	}
	return keys
}
