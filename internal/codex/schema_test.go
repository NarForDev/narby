package codex

import (
	"bufio"
	"encoding/json"
	"flag"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

var updateSchema = flag.Bool("update-schema", false, "regenerate testdata/schema from the installed codex")

const schemaDir = "testdata/schema"

// schemaTypes pairs each message type Narby sends or decodes with its file in
// the output of `codex app-server generate-json-schema`.
var schemaTypes = map[string]any{
	"v1/InitializeParams.json":                        initializeParams{},
	"v1/InitializeResponse.json":                      initializeResponse{},
	"v2/GetAccountParams.json":                        getAccountParams{},
	"v2/GetAccountResponse.json":                      AccountStatus{},
	"v2/LoginAccountParams.json":                      loginAccountParams{},
	"v2/LoginAccountResponse.json":                    Login{},
	"v2/AccountLoginCompletedNotification.json":       LoginCompleted{},
	"v2/ThreadStartParams.json":                       threadStartParams{},
	"v2/ThreadResumeParams.json":                      threadResumeParams{},
	"v2/ThreadStartResponse.json":                     threadResponse{},
	"v2/ThreadForkParams.json":                        threadForkParams{},
	"v2/ThreadForkResponse.json":                      threadResponse{},
	"v2/TurnStartParams.json":                         turnStartParams{},
	"v2/TurnStartResponse.json":                       turnResponse{},
	"v2/TurnInterruptParams.json":                     turnInterruptParams{},
	"v2/TurnSteerParams.json":                         turnSteerParams{},
	"v2/WindowsSandboxReadinessResponse.json":         readinessResponse{},
	"v2/ModelListParams.json":                         modelListParams{},
	"v2/ModelListResponse.json":                       modelListResponse{},
	"v2/ItemStartedNotification.json":                 ItemNotification{},
	"v2/ItemCompletedNotification.json":               ItemNotification{},
	"v2/AgentMessageDeltaNotification.json":           Delta{},
	"v2/ReasoningSummaryTextDeltaNotification.json":   Delta{},
	"v2/ReasoningSummaryPartAddedNotification.json":   SummaryPart{},
	"v2/CommandExecutionOutputDeltaNotification.json": Delta{},
	"v2/TurnCompletedNotification.json":               TurnNotification{},
	"v2/ErrorNotification.json":                       ErrorNotification{},
	"v2/ServerRequestResolvedNotification.json":       RequestResolved{},
	"v2/ThreadTokenUsageUpdatedNotification.json":     TokenUsageNotification{},
	"v2/GetAccountRateLimitsResponse.json":            RateLimits{},
	"CommandExecutionRequestApprovalParams.json":      CommandApproval{},
	"CommandExecutionRequestApprovalResponse.json":    ApprovalDecision{},
	"FileChangeRequestApprovalParams.json":            FileChangeApproval{},
	"FileChangeRequestApprovalResponse.json":          ApprovalDecision{},
}

// usedMethods is every method Narby sends or handles.
var usedMethods = []string{
	"request initialize", "request account/read", "request account/login/start", "request account/logout",
	"request thread/start", "request thread/resume", "request thread/fork", "request turn/start", "request turn/interrupt", "request turn/steer", "request windowsSandbox/readiness", "request model/list",
	"request account/rateLimits/read", "notification thread/tokenUsage/updated",
	"client-notification initialized", "notification account/login/completed",
	"notification item/started", "notification item/completed", "notification item/agentMessage/delta",
	"notification item/reasoning/summaryTextDelta", "notification item/reasoning/summaryPartAdded",
	"notification item/commandExecution/outputDelta",
	"notification turn/completed", "notification error", "notification serverRequest/resolved",
	"server-request item/commandExecution/requestApproval", "server-request item/fileChange/requestApproval",
}

// TestSchemaMatchesCodex checks Narby's messages against a committed slice of
// Codex's generated protocol schema. After updating Codex, run
// `go test ./internal/codex -run Schema -update-schema` and review the diff.
func TestSchemaMatchesCodex(t *testing.T) {
	if *updateSchema {
		regenerateSchema(t)
	}
	methods := readMethods(t)
	for _, m := range usedMethods {
		if !methods[m] {
			t.Errorf("%s is not in the codex protocol", m)
		}
	}
	for file, value := range schemaTypes {
		data, err := os.ReadFile(filepath.Join(schemaDir, filepath.Base(file)))
		if err != nil {
			t.Fatal(err)
		}
		var schema map[string]any
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		defs, _ := schema["definitions"].(map[string]any)
		checkFields(t, filepath.Base(file), schema, defs, reflect.TypeOf(value))
	}
}

// checkFields reports JSON fields of typ that the schema does not define,
// following nested structs into the schema's definitions.
func checkFields(t *testing.T, path string, schema, defs map[string]any, typ reflect.Type) {
	props := map[string]any{}
	for _, variant := range variants(schema, defs) {
		if p, ok := variant["properties"].(map[string]any); ok {
			maps.Copy(props, p)
		}
	}
	for i := range typ.NumField() {
		field := typ.Field(i)
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		prop, ok := props[name].(map[string]any)
		if !ok {
			t.Errorf("%s: field %q is not in the codex schema", path, name)
			continue
		}
		inner := field.Type
		if inner.Kind() == reflect.Pointer {
			inner = inner.Elem()
		}
		if inner.Kind() == reflect.Slice {
			inner = inner.Elem()
			for _, v := range variants(prop, defs) {
				if items, ok := v["items"].(map[string]any); ok {
					prop = items
				}
			}
		}
		if inner.Kind() == reflect.Struct {
			checkFields(t, path+"."+name, prop, defs, inner)
		}
	}
}

// variants resolves a schema into the object schemas it may be: itself, its
// $ref target, and the members of oneOf, anyOf and allOf.
func variants(schema, defs map[string]any) []map[string]any {
	out := []map[string]any{schema}
	if ref, ok := schema["$ref"].(string); ok {
		if target, ok := defs[strings.TrimPrefix(ref, "#/definitions/")].(map[string]any); ok {
			out = append(out, variants(target, defs)...)
		}
	}
	for _, key := range []string{"oneOf", "anyOf", "allOf"} {
		members, _ := schema[key].([]any)
		for _, m := range members {
			if member, ok := m.(map[string]any); ok {
				out = append(out, variants(member, defs)...)
			}
		}
	}
	return out
}

func readMethods(t *testing.T) map[string]bool {
	f, err := os.Open(filepath.Join(schemaDir, "methods.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	methods := map[string]bool{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		if line := scanner.Text(); line != "" && !strings.HasPrefix(line, "#") {
			methods[line] = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return methods
}

func regenerateSchema(t *testing.T) {
	out, err := exec.Command("codex", "--version").Output()
	if err != nil {
		t.Fatalf("codex --version: %v", err)
	}
	generated := t.TempDir()
	if out, err := exec.Command("codex", "app-server", "generate-json-schema", "--out", generated).CombinedOutput(); err != nil {
		t.Fatalf("generate-json-schema: %v %s", err, out)
	}
	if err := os.RemoveAll(schemaDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(schemaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file := range schemaTypes {
		data, err := os.ReadFile(filepath.Join(generated, file))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(schemaDir, filepath.Base(file)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lines := []string{"# Generated by `go test ./internal/codex -run Schema -update-schema` from " + strings.TrimSpace(string(out))}
	for kind, file := range map[string]string{
		"request": "ClientRequest.json", "client-notification": "ClientNotification.json",
		"notification": "ServerNotification.json", "server-request": "ServerRequest.json",
	} {
		data, err := os.ReadFile(filepath.Join(generated, file))
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			OneOf []struct {
				Properties struct {
					Method struct {
						Enum []string `json:"enum"`
					} `json:"method"`
				} `json:"properties"`
			} `json:"oneOf"`
		}
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		for _, v := range schema.OneOf {
			for _, m := range v.Properties.Method.Enum {
				lines = append(lines, kind+" "+m)
			}
		}
	}
	slices.Sort(lines[1:])
	if err := os.WriteFile(filepath.Join(schemaDir, "methods.txt"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
