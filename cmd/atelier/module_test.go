package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zclconf/go-cty/cty"

	"github.com/MichaelThamm/atelier/internal/tftypes"
	"github.com/MichaelThamm/atelier/internal/tfvars"
	"github.com/MichaelThamm/atelier/internal/wrapper"
)

// --- parseModuleAddArgs: --var-file ---

func TestParseModuleAddArgs_VarFile(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"url", "--var-file", "test.tfvars"}, []string{"test.tfvars"}},
		{[]string{"url", "--var-file=prod.tfvars"}, []string{"prod.tfvars"}},
		{[]string{"url", "--var-file", "a.tfvars", "--var-file=b.tfvars"}, []string{"a.tfvars", "b.tfvars"}},
	}
	for _, c := range cases {
		opts, err := parseModuleArgs(c.args)
		if err != nil {
			t.Fatalf("parse(%v): %v", c.args, err)
		}
		if !slices.Equal(opts.VarFiles, c.want) {
			t.Errorf("parse(%v) var files = %v, want %v", c.args, opts.VarFiles, c.want)
		}
	}
	if _, err := parseModuleArgs([]string{"url", "--var-file"}); err == nil {
		t.Error("expected error for --var-file with no value")
	}
}

// --var-file takes one bundle per flag. A comma is part of the value, not a
// separator: several bundles are passed by repeating the flag.
func TestParseModuleAddArgs_VarFileNotCommaSplit(t *testing.T) {
	opts, err := parseModuleArgs([]string{"url", "--var-file", "a,b", "--var-file=c"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"a,b", "c"}; !slices.Equal(opts.VarFiles, want) {
		t.Errorf("VarFiles = %v, want %v", opts.VarFiles, want)
	}
}

// --- parseModuleAddArgs: --var ---

func TestParseModuleAddArgs_Var(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"url", "--var", "a=1"}, []string{"a=1"}},
		{[]string{"url", "--var=a=1"}, []string{"a=1"}},
		{[]string{"url", "--var", "a=1", "--var=b=2"}, []string{"a=1", "b=2"}},
		// A value may contain '='; only the first one splits.
		{[]string{"url", "--var", "url=http://host:8333/x?a=b"}, []string{"url=http://host:8333/x?a=b"}},
	}
	for _, c := range cases {
		opts, err := parseModuleArgs(c.args)
		if err != nil {
			t.Fatalf("parse(%v): %v", c.args, err)
		}
		if !slices.Equal(opts.Vars, c.want) {
			t.Errorf("parse(%v) vars = %v, want %v", c.args, opts.Vars, c.want)
		}
	}
	if _, err := parseModuleArgs([]string{"url", "--var"}); err == nil {
		t.Error("expected error for --var with no value")
	}
	if _, err := parseModuleArgs([]string{"url", "--var", "novalue"}); err == nil {
		t.Error("expected error for --var without =")
	}
}

func TestParseModuleArgs_VarPaths(t *testing.T) {
	cases := []struct {
		pair    string
		wantErr bool
	}{
		{"name=value", false},
		{"labels.app/name=hello=world", false},
		{"labels.123=value", false},
		{"labels.a b=value", false},
		{"settings.parent.child=", false},
		{"名.键=value", false},
		{".name=value", true},
		{"name.=value", true},
		{"name..child=value", true},
		{"1name.child=value", true},
		{"bad/name.child=value", true},
		{"=value", true},
		{"name.child", true},
	}
	for _, tc := range cases {
		for _, separate := range []bool{true, false} {
			args := []string{"url", "--var=" + tc.pair}
			if separate {
				args = []string{"url", "--var", tc.pair}
			}
			t.Run(strings.Join(args[1:], " "), func(t *testing.T) {
				opts, err := parseModuleArgs(args)
				if (err != nil) != tc.wantErr {
					t.Fatalf("parseModuleArgs(%q) error = %v, wantErr %v", args, err, tc.wantErr)
				}
				if err == nil && !slices.Equal(opts.Vars, []string{tc.pair}) {
					t.Errorf("Vars = %q, want %q", opts.Vars, tc.pair)
				}
			})
		}
	}
}

func TestVarsToMap_SplitsOnFirstEquals(t *testing.T) {
	got := varsToMap([]string{"a=1", "url=http://h:1/x?y=z"})
	if got["a"] != "1" {
		t.Errorf("a = %q, want 1", got["a"])
	}
	if got["url"] != "http://h:1/x?y=z" {
		t.Errorf("url = %q, want the whole value", got["url"])
	}
}

func TestParseModuleAddArgs_ListVarFiles(t *testing.T) {
	opts, err := parseModuleArgs([]string{"url", "--list-var-files"})
	if err != nil {
		t.Fatal(err)
	}
	if !opts.ListVarFiles {
		t.Error("ListVarFiles not set")
	}
}

// --- applyVarFlags ---

// applyVarFlags encodes the rule `add` relies on: a --var-file seeds
// values, then --var overrides win. This pins that ordering at the shared
// helper, so a refactor of either caller cannot silently flip it.
func TestApplyVarFlags_VarWinsOverVarFile(t *testing.T) {
	dir := t.TempDir()
	bundle := filepath.Join(dir, "seed.tfvars")
	if err := os.WriteFile(bundle, []byte("name = \"from-file\"\nreplicas = 2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	state := &wrapper.State{
		Vars: []tfvars.Variable{
			{Name: "name", Type: &tftypes.Type{Kind: tftypes.KindString}},
			{Name: "replicas", Type: &tftypes.Type{Kind: tftypes.KindNumber}, HasDefault: true, Default: cty.NumberIntVal(1)},
		},
		Values: map[string]cty.Value{},
	}

	err := applyVarFlags(state, dir, "", "", []string{bundle}, []string{"name=from-var"}, false)
	if err != nil {
		t.Fatalf("applyVarFlags: %v", err)
	}
	if v := state.Values["name"]; v.AsString() != "from-var" {
		t.Errorf("name = %v, want --var to win over the var-file", v)
	}
	if v := state.Values["replicas"]; v.AsBigFloat().String() != "2" {
		t.Errorf("replicas = %v, want 2 from the var-file", v)
	}
}

func TestApplyVarFlags_DottedMapKey(t *testing.T) {
	state := &wrapper.State{
		Vars: []tfvars.Variable{{Name: "labels", Type: &tftypes.Type{
			Kind: tftypes.KindMap, Element: &tftypes.Type{Kind: tftypes.KindString},
		}}},
		Values: map[string]cty.Value{"labels": cty.ObjectVal(map[string]cty.Value{"other": cty.StringVal("kept")})},
	}
	if err := applyVarFlags(state, t.TempDir(), "", "", nil, []string{"labels.app/name=value"}, false); err != nil {
		t.Fatal(err)
	}
	labels := state.Values["labels"].AsValueMap()
	if !labels["app/name"].RawEquals(cty.StringVal("value")) || !labels["other"].RawEquals(cty.StringVal("kept")) {
		t.Errorf("labels = %v, want new key and existing sibling", labels)
	}
}

func TestApplyVarFlags_PathErrorsAreFatalAndRootErrorsWarn(t *testing.T) {
	state := &wrapper.State{Vars: []tfvars.Variable{{Name: "name", Type: &tftypes.Type{Kind: tftypes.KindString}}}}
	stderr, err := captureStderr(t, func() error {
		return applyVarFlags(state, t.TempDir(), "", "", nil, []string{"unknown=value", "name.child=value"}, false)
	})
	if err == nil || !strings.Contains(err.Error(), "name.child") {
		t.Fatalf("expected a path error naming name.child, got %v", err)
	}
	if !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, "unknown") {
		t.Errorf("root warning missing from stderr: %q", stderr)
	}
}

func TestApplyVarFlags_RootErrorRemainsWarning(t *testing.T) {
	stderr, err := captureStderr(t, func() error {
		return applyVarFlags(&wrapper.State{}, t.TempDir(), "", "", nil, []string{"unknown=value"}, false)
	})
	if err != nil || !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, "unknown") {
		t.Fatalf("got error %v and stderr %q, want warning only", err, stderr)
	}
}

// A --var-file name that matches nothing is skipped with a warning, not fatal:
// a gallery entry's preset may be superseded by a bundle the user supplies.
func TestApplyVarFlags_MissingFileIsSkipped(t *testing.T) {
	state := &wrapper.State{
		Vars: []tfvars.Variable{
			{Name: "name", Type: &tftypes.Type{Kind: tftypes.KindString}},
		},
		Values: map[string]cty.Value{},
	}
	if err := applyVarFlags(state, t.TempDir(), "", "", []string{"nope.tfvars"}, nil, false); err != nil {
		t.Fatalf("a missing --var-file must be skipped, not fatal: %v", err)
	}
	// A name that resolves in a later source must still apply.
	dir := t.TempDir()
	bundle := filepath.Join(dir, "seed.tfvars")
	if err := os.WriteFile(bundle, []byte("name = \"from-file\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := applyVarFlags(state, dir, "", "", []string{bundle}, nil, false); err != nil {
		t.Fatalf("applyVarFlags: %v", err)
	}
	if v := state.Values["name"]; v.AsString() != "from-file" {
		t.Errorf("name = %v, want from-file", v)
	}
}

func TestApplyVarFlags_MissingFileIsFatalUnderStrict(t *testing.T) {
	// A bundle that resolved to nothing writes a wrapper missing every value it
	// held, and the wrapper looks fine. Under --strict that must not pass.
	err := applyVarFlags(&wrapper.State{Values: map[string]cty.Value{}},
		t.TempDir(), "", "", []string{"typo-in-the-name"}, nil, true)
	if err == nil {
		t.Fatal("an unresolvable --var-file was accepted under --strict")
	}
	if !strings.Contains(err.Error(), "typo-in-the-name") {
		t.Errorf("error does not name the bundle: %v", err)
	}
}

// --- sanitizeBlockName ---

func TestSanitizeBlockName_Hyphens(t *testing.T) {
	got := sanitizeBlockName("my-module")
	if got != "my_module" {
		t.Errorf("got %q, want my_module", got)
	}
}

func TestSanitizeBlockName_Dots(t *testing.T) {
	got := sanitizeBlockName("my.module")
	if got != "my_module" {
		t.Errorf("got %q, want my_module", got)
	}
}

func TestSanitizeBlockName_LeadingDigits(t *testing.T) {
	got := sanitizeBlockName("123module")
	if got != "module" {
		t.Errorf("got %q, want module", got)
	}
}

func TestSanitizeBlockName_SpecialChars(t *testing.T) {
	got := sanitizeBlockName("foo@bar$baz{qux}")
	if got != "foobarbazqux" {
		t.Errorf("got %q, want foobarbazqux", got)
	}
}

func TestSanitizeBlockName_Spaces(t *testing.T) {
	got := sanitizeBlockName("my module")
	if got != "mymodule" {
		t.Errorf("got %q, want mymodule", got)
	}
}

func TestSanitizeBlockName_Empty(t *testing.T) {
	got := sanitizeBlockName("@#$")
	if got != "module" {
		t.Errorf("got %q, want module (fallback)", got)
	}
}

func TestSanitizeBlockName_LeadingDigitsAndSpecial(t *testing.T) {
	got := sanitizeBlockName("123@#$")
	if got != "module" {
		t.Errorf("got %q, want module (fallback)", got)
	}
}

func TestSanitizeBlockName_AlreadyValid(t *testing.T) {
	got := sanitizeBlockName("valid_name")
	if got != "valid_name" {
		t.Errorf("got %q, want valid_name", got)
	}
}

func TestSanitizeBlockName_Underscores(t *testing.T) {
	got := sanitizeBlockName("a_b_c")
	if got != "a_b_c" {
		t.Errorf("got %q, want a_b_c", got)
	}
}

// --- uniqueBlockName ---

func TestUniqueBlockName_NoCollision(t *testing.T) {
	got := uniqueBlockName("cos_lite", nil)
	if got != "cos_lite" {
		t.Errorf("got %q, want cos_lite", got)
	}
}

func TestUniqueBlockName_Collision(t *testing.T) {
	existing := []wrapper.ModuleBlockInfo{
		{Name: "cos_lite"},
	}
	got := uniqueBlockName("cos_lite", existing)
	if got != "cos_lite_2" {
		t.Errorf("got %q, want cos_lite_2", got)
	}
}

func TestUniqueBlockName_MultipleCollisions(t *testing.T) {
	existing := []wrapper.ModuleBlockInfo{
		{Name: "cos_lite"},
		{Name: "cos_lite_2"},
		{Name: "cos_lite_3"},
	}
	got := uniqueBlockName("cos_lite", existing)
	if got != "cos_lite_4" {
		t.Errorf("got %q, want cos_lite_4", got)
	}
}

func TestUniqueBlockName_EmptyExisting(t *testing.T) {
	got := uniqueBlockName("anything", []wrapper.ModuleBlockInfo{})
	if got != "anything" {
		t.Errorf("got %q, want anything", got)
	}
}

// --- parseModuleArgs: --dir ---

func TestParseModuleArgs_Dir(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"url", "--dir", "cos-lite"}, "cos-lite"},
		{[]string{"url", "--dir=cos-lite"}, "cos-lite"},
		{[]string{"url"}, ""},
	} {
		opts, err := parseModuleArgs(c.args)
		if err != nil {
			t.Fatalf("parse(%v): %v", c.args, err)
		}
		if opts.Dir != c.want {
			t.Errorf("parse(%v) Dir = %q, want %q", c.args, opts.Dir, c.want)
		}
	}
	if _, err := parseModuleArgs([]string{"url", "--dir"}); err == nil {
		t.Error("expected error for --dir with no value")
	}
}

// --- unsetRequiredVars ---

func TestUnsetRequiredVars(t *testing.T) {
	state := &wrapper.State{
		Vars: []tfvars.Variable{
			{Name: "required_unset"},
			{Name: "required_set"},
			{Name: "required_null"},
			{Name: "required_wired"},
			{Name: "optional", HasDefault: true, Default: cty.StringVal("x")},
		},
		Values: map[string]cty.Value{
			"required_set":  cty.StringVal("v"),
			"required_null": cty.NullVal(cty.String),
		},
		// A wired reference is an input Terraform can resolve and Atelier
		// cannot, so it must not be reported as missing.
		UnknownAttrs: []wrapper.RawAttr{
			{Name: "required_wired", RawExpr: []byte("module.loki.endpoint")},
		},
	}
	got := unsetRequiredVars(state)
	want := []string{"required_unset", "required_null"}
	if !slices.Equal(got, want) {
		t.Errorf("unsetRequiredVars = %v, want %v", got, want)
	}
}

func TestUnsetRequiredVars_none(t *testing.T) {
	state := &wrapper.State{
		Vars:   []tfvars.Variable{{Name: "a"}, {Name: "b", HasDefault: true, Default: cty.NumberIntVal(1)}},
		Values: map[string]cty.Value{"a": cty.StringVal("v")},
	}
	if got := unsetRequiredVars(state); len(got) != 0 {
		t.Errorf("unsetRequiredVars = %v, want none", got)
	}
}

// --- checkApplyTarget ---

func TestCheckApplyTarget(t *testing.T) {
	base := t.TempDir()

	if err := checkApplyTarget(filepath.Join(base, "new"), "pick another"); err != nil {
		t.Errorf("missing target: %v", err)
	}

	empty := filepath.Join(base, "empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := checkApplyTarget(empty, "pick another"); err != nil {
		t.Errorf("empty target: %v", err)
	}

	nonEmpty := filepath.Join(base, "full")
	if err := os.Mkdir(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nonEmpty, "main.tf"), []byte("# existing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := checkApplyTarget(nonEmpty, "pick another")
	if err == nil {
		t.Fatal("expected an error for a non-empty target")
	}
	// The remedy names the caller's own flags, which differ per verb.
	if !strings.Contains(err.Error(), "pick another") {
		t.Errorf("error = %q, want it to carry the remedy", err)
	}

	file := filepath.Join(base, "afile")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkApplyTarget(file, "pick another"); err == nil {
		t.Error("expected an error when the target is a file")
	}
}

// --- existingWrapperTarget: which wrapper a command composes into ---

// wrapperDirWithMainTF creates a directory holding a main.tf — a wrapper as far
// as the additive case is concerned.
func wrapperDirWithMainTF(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "main.tf"), []byte("# wrapper\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestExistingWrapperTarget covers the rule that makes composition reachable
// again (ADR-0044): a target holding a main.tf is the additive case for both
// `add` and `apply`, named by --dir or implied by the CWD.
func TestExistingWrapperTarget(t *testing.T) {
	base := t.TempDir()
	wrapper := wrapperDirWithMainTF(t, filepath.Join(base, "cos-lite"))
	sibling := wrapperDirWithMainTF(t, filepath.Join(base, "other"))
	plain := filepath.Join(base, "plain")
	if err := os.Mkdir(plain, 0o755); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		cwd  string
		dir  string
		want string
	}{
		{"cwd is a wrapper", wrapper, "", wrapper},
		{"dir names a wrapper", plain, wrapper, wrapper},
		{"dir relative to cwd", base, "cos-lite", wrapper},
		{"dir wins over a wrapper cwd", wrapper, sibling, sibling},
		{"dir trailing separator", plain, wrapper + string(filepath.Separator), wrapper},
		{"cwd holds no main.tf", plain, "", ""},
		{"dir holds no main.tf", wrapper, plain, ""},
		{"dir does not exist", plain, filepath.Join(base, "absent"), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := existingWrapperTarget(c.cwd, c.dir); got != c.want {
				t.Errorf("existingWrapperTarget(%q, %q) = %q, want %q", c.cwd, c.dir, got, c.want)
			}
		})
	}
}

// TestRequireNoUnsetRequiredVars checks the gate that stops `apply` before
// Terraform would reject the run, in both the scaffold and compose paths.
func TestRequireNoUnsetRequiredVars(t *testing.T) {
	state := &wrapper.State{
		Vars: []tfvars.Variable{
			{Name: "model_uuid"},
			{Name: "units", HasDefault: true, Default: cty.NumberIntVal(1)},
		},
		Values: map[string]cty.Value{},
	}
	err := requireNoUnsetRequiredVars(state, "/tmp/w", "fix it")
	if err == nil {
		t.Fatal("expected an error naming the unset required variable")
	}
	if !strings.Contains(err.Error(), "model_uuid") {
		t.Errorf("error should name the missing variable; got %v", err)
	}
	if !strings.Contains(err.Error(), "fix it") {
		t.Errorf("error should carry the caller's recovery hint; got %v", err)
	}
	if !strings.Contains(err.Error(), "/tmp/w") {
		t.Errorf("error should name the target; got %v", err)
	}
	if strings.Contains(err.Error(), "units") {
		t.Errorf("a variable with a default is not required; got %v", err)
	}

	state.Values["model_uuid"] = cty.StringVal("0000")
	if err := requireNoUnsetRequiredVars(state, "/tmp/w", "fix it"); err != nil {
		t.Errorf("all required variables set: %v", err)
	}
}

// --- runModuleList: --no-headers and the empty state ---

// The listing's header row is brace-hideable so the table pipes into other
// tools without a leading text line.
func TestRunModuleList_noHeaders(t *testing.T) {
	withWrapperDir(t, `module "demo" { source = "git::https://example.com/demo.git?ref=v1" }`)
	out, err := captureStdout(t, func() error { return runModuleList([]string{"--no-headers"}) })
	if err != nil {
		t.Fatalf("runModuleList: %v", err)
	}
	if strings.Contains(out, "NAME") {
		t.Errorf("--no-headers still printed the header:\n%s", out)
	}
	if !strings.Contains(out, "demo") {
		t.Errorf("--no-headers dropped the row:\n%s", out)
	}
}

// The no-wrapper and no-modules messages are diagnostics, not data: they go to
// stderr and the command still exits 0, so a script can separate them from the
// table.
func TestRunModuleList_emptyGoesToStderr(t *testing.T) {
	t.Run("not a wrapper", func(t *testing.T) {
		withWrapperDir(t, "")
		out, err := captureStdout(t, func() error { return runModuleList(nil) })
		if err != nil {
			t.Fatalf("runModuleList: %v", err)
		}
		if out != "" {
			t.Errorf("empty state wrote to stdout: %q", out)
		}
		msg, _ := captureStderr(t, func() error { return runModuleList(nil) })
		if !strings.Contains(msg, "Not a wrapper directory") {
			t.Errorf("message not on stderr: %q", msg)
		}
	})
	t.Run("no modules", func(t *testing.T) {
		withWrapperDir(t, "# a wrapper with no modules\n")
		out, err := captureStdout(t, func() error { return runModuleList(nil) })
		if err != nil {
			t.Fatalf("runModuleList: %v", err)
		}
		if out != "" {
			t.Errorf("empty state wrote to stdout: %q", out)
		}
		msg, _ := captureStderr(t, func() error { return runModuleList(nil) })
		if !strings.Contains(msg, "No modules found") {
			t.Errorf("message not on stderr: %q", msg)
		}
	})
}

// withWrapperDir chdirs into a temp directory holding main.tf content (empty
// means no main.tf at all) for the duration of the test.
func withWrapperDir(t *testing.T, main string) {
	t.Helper()
	dir := t.TempDir()
	if main != "" {
		if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(main), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(old) })
}

// --- parseModuleArgs: --depth ---

func TestParseModuleArgs_Depth(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantDepth int
		wantSet   bool
	}{
		{"default is shallow", []string{"url"}, 1, false},
		{"explicit value", []string{"url", "--depth", "5"}, 5, true},
		{"explicit equals", []string{"url", "--depth=3"}, 3, true},
		{"zero is full clone", []string{"url", "--depth", "0"}, 0, true},
		{"no-depth is full clone", []string{"url", "--no-depth"}, 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			opts, err := parseModuleArgs(c.args)
			if err != nil {
				t.Fatalf("parse(%v): %v", c.args, err)
			}
			if opts.Depth != c.wantDepth || opts.DepthSet != c.wantSet {
				t.Errorf("parse(%v) depth = (%d, set %v), want (%d, %v)",
					c.args, opts.Depth, opts.DepthSet, c.wantDepth, c.wantSet)
			}
		})
	}
	for _, bad := range [][]string{{"url", "--depth", "-1"}, {"url", "--depth", "abc"}, {"url", "--depth"}} {
		if _, err := parseModuleArgs(bad); err == nil {
			t.Errorf("parse(%v) accepted an invalid --depth", bad)
		}
	}
}
