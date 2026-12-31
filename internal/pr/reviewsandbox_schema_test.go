package pr

// Test plan: the reviewer's --settings document must be one Claude Code
// ACCEPTS (forgectl#694, round 3).
//
// Claude Code validates a --settings document as a whole, and in -p mode a
// document that fails validation is dropped without a word: permissions,
// sandbox, and disableAllHooks go together, and the reviewer runs
// unconfined. A single wrong-typed key did exactly that once
// (sandbox.network.allowMachLookup emitted as a boolean; it is an array).
// Asserting what the document SAYS cannot catch that; these tests assert it
// would be LOADED.
//
//   [x] every document reviewSettingsJSON emits validates against the
//       vendored Claude Code settings schema (testdata/, header names its
//       source and version); remote and local profiles
//   [x] control: the round-2 shape (allowMachLookup: false) and a typoed
//       key both FAIL that schema, so the check can go red
//   [x] the top-level keys the posture rests on are present by exact
//       spelling (the schema's top level admits any key)
//   [x] live contract, gated: `claude doctor` reports no invalid setting for
//       the emitted document, after a negative control proves it flags one
//       it must reject (FORGECTL_REQUIRE_CLAUDE_CONTRACT=1 makes a missing
//       claude a failure rather than a skip)

import (
	"context"
	"encoding/json"
	"os"
	osexec "os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

// settingsSchema loads and resolves the vendored schema.
func settingsSchema(t *testing.T) *jsonschema.Resolved {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(filepath.Join("testdata", "claude-code-settings.schema.json")))
	if err != nil {
		t.Fatalf("read vendored schema: %v", err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatalf("parse vendored schema: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve vendored schema: %v", err)
	}
	return resolved
}

// emittedDocuments returns every settings document the dispatch can produce:
// a remote review on each host shape, and a local review.
func emittedDocuments(t *testing.T) map[string]string {
	t.Helper()
	ws := t.TempDir()
	docs := map[string]string{}
	for _, host := range []string{"github.com", "acme.ghe.com", "ghe.corp.example"} {
		perms, err := remoteProfile(host, Ref{Owner: "o", Repo: "r", Number: 42})
		if err != nil {
			t.Fatal(err)
		}
		doc, err := reviewSettingsJSON(ws, "", host, perms)
		if err != nil {
			t.Fatal(err)
		}
		docs["remote "+host] = doc
	}
	doc, err := reviewSettingsJSON(ws, "", "", mustLocalProfile(t, filepath.Join(t.TempDir(), "findings")))
	if err != nil {
		t.Fatal(err)
	}
	docs["local"] = doc

	// Relocated credential stores add absolute, //-rooted rules and absolute
	// denyRead entries; those must validate too.
	orig := credentialEnv
	credentialEnv = func(k string) (string, bool) {
		switch k {
		case "XDG_CONFIG_HOME":
			return "/srv/xdg", true
		case "GH_CONFIG_DIR":
			return "/srv/gh", true
		case "AWS_SHARED_CREDENTIALS_FILE":
			return "/srv/aws/credentials", true
		}
		return "", false
	}
	defer func() { credentialEnv = orig }()
	doc, err = reviewSettingsJSON(ws, "", "", mustLocalProfile(t, filepath.Join(t.TempDir(), "findings")))
	if err != nil {
		t.Fatal(err)
	}
	docs["local relocated"] = doc
	return docs
}

// TestReviewProviderEnv_CoversTheSchemasProviders fails when a refreshed schema
// names a model provider the reviewer's environment would drop. Every provider
// has a CLAUDE_CODE_SKIP_<name>_AUTH beside its CLAUDE_CODE_USE_<name>.
func TestReviewProviderEnv_CoversTheSchemasProviders(t *testing.T) {
	data, err := os.ReadFile(filepath.Clean(filepath.Join("testdata", "claude-code-settings.schema.json")))
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties struct {
			Env struct {
				Properties map[string]json.RawMessage `json:"properties"`
			} `json:"env"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(data, &schema); err != nil {
		t.Fatal(err)
	}
	providers := 0
	for key := range schema.Properties.Env.Properties {
		name, ok := strings.CutPrefix(key, "CLAUDE_CODE_SKIP_")
		if !ok {
			continue
		}
		if name, ok = strings.CutSuffix(name, "_AUTH"); !ok {
			continue
		}
		providers++
		for _, want := range []string{key, "CLAUDE_CODE_USE_" + name} {
			if !slices.Contains(reviewProviderEnv, want) {
				t.Errorf("reviewProviderEnv lacks %s", want)
			}
		}
	}
	if providers < 5 {
		t.Fatalf("found %d providers in the schema, want at least 5: the names changed, so this test covers nothing", providers)
	}
}

func decodeInstance(t *testing.T, doc string) map[string]any {
	t.Helper()
	var instance map[string]any
	if err := json.Unmarshal([]byte(doc), &instance); err != nil {
		t.Fatalf("settings are not JSON: %v", err)
	}
	return instance
}

func TestReviewSettingsJSON_ValidatesAgainstTheSettingsSchema(t *testing.T) {
	schema := settingsSchema(t)
	for name, doc := range emittedDocuments(t) {
		instance := decodeInstance(t, doc)
		if err := schema.Validate(instance); err != nil {
			t.Errorf("%s: the reviewer's --settings document fails the Claude Code settings schema, "+
				"so Claude Code would drop ALL of it (permissions, sandbox, hooks) and run the reviewer unconfined: %v", name, err)
		}
		// The schema's top level allows any key (additionalProperties: true),
		// so a misspelled top-level key would pass it silently. Pin the ones
		// the posture rests on by their exact spelling.
		if instance["disableAllHooks"] != true {
			t.Errorf("%s: top-level disableAllHooks = %v, want true under that exact key", name, instance["disableAllHooks"])
		}
		perms, ok := instance["permissions"].(map[string]any)
		if !ok {
			t.Errorf("%s: no top-level permissions object under that exact key", name)
			continue
		}
		for _, key := range []string{"allow", "deny"} {
			if list, ok := perms[key].([]any); !ok || len(list) == 0 {
				t.Errorf("%s: permissions.%s = %v, want a non-empty list", name, key, perms[key])
			}
		}
		if _, ok := instance["sandbox"].(map[string]any); !ok {
			t.Errorf("%s: no top-level sandbox object under that exact key", name)
		}
	}
}

// TestSettingsSchema_RejectsTheShapesThatVoidTheDocument is the control: the
// schema check above is only worth having if it goes red on the defect it
// exists for.
func TestSettingsSchema_RejectsTheShapesThatVoidTheDocument(t *testing.T) {
	schema := settingsSchema(t)
	perms, err := remoteProfile("github.com", Ref{Owner: "o", Repo: "r", Number: 42})
	if err != nil {
		t.Fatal(err)
	}
	good, err := reviewSettingsJSON(t.TempDir(), "", "github.com", perms)
	if err != nil {
		t.Fatal(err)
	}
	mutations := map[string]func(doc map[string]any){
		// The round-2 document (fd0f3d2): a boolean where the schema wants
		// an array of service names.
		"allowMachLookup as a boolean": func(doc map[string]any) {
			doc["sandbox"].(map[string]any)["network"].(map[string]any)["allowMachLookup"] = false
		},
		"a typoed sandbox key": func(doc map[string]any) {
			doc["sandbox"].(map[string]any)["failIfUnavailible"] = true
		},
		"a boolean given as a string": func(doc map[string]any) {
			doc["sandbox"].(map[string]any)["enabled"] = "true"
		},
	}
	for name, mutate := range mutations {
		instance := decodeInstance(t, good)
		mutate(instance)
		if err := schema.Validate(instance); err == nil {
			t.Errorf("%s: the schema accepted it, so the schema check could not catch this class", name)
		}
	}
}

// TestReviewSettingsJSON_ClaudeDoctorAcceptsIt asks the installed claude,
// which is the authority the vendored schema only approximates. `claude
// doctor` validates the settings files in its working directory and lists
// any it would reject under "Invalid settings"; a --settings document is
// validated by the same rules, so each emitted document is placed as a
// project settings file in a scratch directory and checked there.
//
// A negative control runs first: a document with the round-2 defect
// (allowMachLookup as a boolean) MUST be flagged. Without it this test could
// never go red — a path spelled differently from the one doctor prints (macOS
// temp dirs sit behind the /var -> /private/var symlink, and doctor prints the
// physical path), or a reworded "Invalid settings" heading, would pass every
// document unread.
func TestReviewSettingsJSON_ClaudeDoctorAcceptsIt(t *testing.T) {
	claude := liveClaude(t)

	docs := emittedDocuments(t)
	bad := decodeInstance(t, docs["local"])
	bad["sandbox"].(map[string]any)["network"].(map[string]any)["allowMachLookup"] = false
	badDoc, err := json.Marshal(bad) // termsafe:allow-raw-json test fixture, never command output
	if err != nil {
		t.Fatal(err)
	}
	if flagged, block := doctorFlags(t, claude, string(badDoc)); !flagged {
		t.Fatalf("negative control: claude doctor did not flag a document it must reject "+
			"(allowMachLookup as a boolean), so this test cannot see a rejection at all. Doctor output:\n%s", block)
	}

	for name, doc := range docs {
		if flagged, block := doctorFlags(t, claude, doc); flagged {
			t.Errorf("%s: claude rejects the reviewer's settings document, so it would drop all of it:%s", name, block)
		}
	}
}

// liveClaude returns the installed claude for a contract test, or skips.
// FORGECTL_REQUIRE_CLAUDE_CONTRACT=1 turns a skip into a failure when claude
// is missing, and runs the test in the cases it would otherwise sit out.
//
// It skips when HOME is not the account's own home on macOS. claude looks for
// its login in the keychain under HOME, and with none there macOS puts a
// "keychain cannot be found" dialog on the screen of whoever is at the machine.
func liveClaude(t *testing.T) string {
	t.Helper()
	required := os.Getenv("FORGECTL_REQUIRE_CLAUDE_CONTRACT") == "1"
	claude, err := osexec.LookPath("claude")
	if err != nil {
		if required {
			t.Fatalf("claude is not on PATH and FORGECTL_REQUIRE_CLAUDE_CONTRACT=1")
		}
		t.Skip("claude is not on PATH; set FORGECTL_REQUIRE_CLAUDE_CONTRACT=1 to make this a failure")
	}
	if required {
		return claude
	}
	if testing.Short() {
		t.Skip("-short: the claude contract check starts claude")
	}
	if runtime.GOOS == "darwin" {
		account, err := user.Current()
		if err != nil {
			t.Fatal(err)
		}
		if home := os.Getenv("HOME"); !sameFile(home, account.HomeDir) {
			t.Skipf("HOME is %q, not the account's home, so claude would raise a macOS keychain dialog", home)
		}
	}
	return claude
}

// sameFile reports whether a and b both exist and are the same file.
func sameFile(a, b string) bool {
	ai, errA := os.Stat(a) //nolint:gosec // G703: a is HOME, stat'ed to compare and never opened
	bi, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ai, bi)
}

// doctorFlags writes doc as a project settings file in a fresh scratch
// directory, runs `claude doctor` there, and reports whether doctor lists
// that file under "Invalid settings", with the text it matched against.
// The directory is symlink-resolved first, because doctor prints the
// physical path.
func doctorFlags(t *testing.T, claude, doc string) (bool, string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	settingsPath := filepath.Join(dir, ".claude", "settings.json")
	if err := os.WriteFile(settingsPath, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	cmd := osexec.CommandContext(ctx, claude, "doctor") //nolint:gosec // G204: the claude binary resolved on PATH, fixed arguments
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CLAUDECODE=")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("claude doctor: %v\n%s", err, out)
	}
	text := string(out)
	if !strings.Contains(text, "Claude Code doctor") {
		t.Fatalf("claude doctor printed nothing recognisable:\n%s", text)
	}
	_, after, found := strings.Cut(text, "Invalid settings")
	if !found {
		return false, text
	}
	block, _, _ := strings.Cut(after, "\n\n")
	return strings.Contains(block, settingsPath), block
}
