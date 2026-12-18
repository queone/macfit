package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/queone/gkit/color"
	"github.com/queone/gkit/lockbox"
	"github.com/queone/gkit/update"
)

// testKDF keeps passphrase derivation fast in tests.
var testKDF = lockbox.KDF{Time: 1, Memory: 8 * 1024, Threads: 1}

// testNow is the fixed clock every harness starts with.
var testNow = time.Date(2026, 9, 23, 17, 55, 2, 0, time.Local)

// line renders the plain, padded status line the CLI prints for a target.
func line(word, target string) string {
	return fmt.Sprintf("%-*s%s\n", statusWidth, word, target)
}

type harness struct {
	t     *testing.T
	app   *app
	out   *bytes.Buffer
	errb  *bytes.Buffer
	root  string
	home  string
	store string
	keys  *lockbox.MemoryKeyStore
}

func testEnv(home string) lockbox.Env {
	return lockbox.Env{
		Home:       home,
		ConfigHome: filepath.Join(home, ".config"),
		DataHome:   filepath.Join(home, ".local", "share"),
		StateHome:  filepath.Join(home, ".local", "state"),
		CacheHome:  filepath.Join(home, ".cache"),
		ClaudeDir:  filepath.Join(home, ".config", "claude"),
	}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(filepath.Join(home, ".config", "git"), 0o755); err != nil {
		t.Fatal(err)
	}
	synced := filepath.Join(root, "synced")
	if err := os.MkdirAll(synced, 0o755); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, out: &bytes.Buffer{}, errb: &bytes.Buffer{}, root: root, home: home,
		store: filepath.Join(synced, "macfit.store"), keys: &lockbox.MemoryKeyStore{}}
	h.app = &app{
		stdout: h.out, stderr: h.errb, keys: h.keys, env: testEnv(home), host: "a", user: "tester", kdf: testKDF, goos: "darwin",
		isTerminal: func() bool { return true },
		readSecret: func(string) ([]byte, error) { return []byte("pw"), nil },
		readLine:   func(string) (string, error) { return "", nil },
		now:        func() time.Time { return testNow },
		// No test reaches the module proxy; update tests swap in their own result.
		checkUpdate: func() (update.Result, error) {
			return update.Result{Current: thisVersion, Skipped: "no network in tests"}, nil
		},
	}
	h.app.approve = h.app.confirmApproval
	return h
}

// keyID returns the key id in the harness store's header.
func (h *harness) keyID() string {
	h.t.Helper()
	b, err := os.ReadFile(h.store)
	if err != nil {
		h.t.Fatal(err)
	}
	hdr, err := lockbox.ParseHeader(b)
	if err != nil {
		h.t.Fatal(err)
	}
	return lockbox.KeyIDString(hdr.KeyID)
}

// lastSave reads this Mac's last-save record for the harness store.
func (h *harness) lastSave() lockbox.LastSave {
	h.t.Helper()
	b, err := os.ReadFile(h.app.lastSaveFile(h.keyID()))
	if err != nil {
		h.t.Fatal(err)
	}
	var rec lockbox.LastSave
	if err := json.Unmarshal(b, &rec); err != nil {
		h.t.Fatal(err)
	}
	return rec
}

// replaceWithOtherMacSave plays Mac b: it opens the store bytes in base,
// applies change, saves, and puts the result where the harness store was,
// the way iCloud Drive replaces one Mac's copy with another's.
func (h *harness) replaceWithOtherMacSave(base []byte, change func(*lockbox.Store)) {
	h.t.Helper()
	other := filepath.Join(h.root, "other.store")
	if err := os.WriteFile(other, base, 0o600); err != nil {
		h.t.Fatal(err)
	}
	hdr, err := lockbox.ParseHeader(base)
	if err != nil {
		h.t.Fatal(err)
	}
	st, err := lockbox.Load(other, h.keys.Keys[lockbox.KeyIDString(hdr.KeyID)])
	if err != nil {
		h.t.Fatal(err)
	}
	change(st)
	if _, err := st.SaveLogged(lockbox.SaveInfo{Host: "b", User: "tester", Action: "push from b", At: testNow}); err != nil {
		h.t.Fatal(err)
	}
	st.Close()
	if err := os.Rename(other, h.store); err != nil {
		h.t.Fatal(err)
	}
}

// entryNamed finds the entry with target in st.
func entryNamed(t *testing.T, st *lockbox.Store, target string) lockbox.Entry {
	t.Helper()
	all, err := st.Entries()
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range all {
		if e.Target == target {
			return e
		}
	}
	t.Fatalf("no entry %s", target)
	return lockbox.Entry{}
}

// run executes macfit against the harness store through -s.
func (h *harness) run(args ...string) (int, string, string) {
	return h.runRaw(append([]string{"-s", h.store}, args...)...)
}

// runRaw executes macfit with the arguments as given, no -s added.
func (h *harness) runRaw(args ...string) (int, string, string) {
	h.out.Reset()
	h.errb.Reset()
	code := h.app.run(args)
	return code, h.out.String(), h.errb.String()
}

func (h *harness) mustRun(args ...string) string {
	h.t.Helper()
	code, out, errs := h.run(args...)
	if code != 0 {
		h.t.Fatalf("macfit %s: exit %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, out, errs)
	}
	return out
}

func (h *harness) mustFail(want int, args ...string) (string, string) {
	h.t.Helper()
	code, out, errs := h.run(args...)
	if code != want {
		h.t.Fatalf("macfit %s: exit %d, want %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), code, want, out, errs)
	}
	return out, errs
}

func (h *harness) write(rel, content string, mode os.FileMode) string {
	h.t.Helper()
	p := filepath.Join(h.home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		h.t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *harness) read(rel string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join(h.home, rel))
	if err != nil {
		h.t.Fatal(err)
	}
	return string(b)
}

func (h *harness) mode(rel string) os.FileMode {
	h.t.Helper()
	info, err := os.Stat(filepath.Join(h.home, rel))
	if err != nil {
		h.t.Fatal(err)
	}
	return info.Mode().Perm()
}

func (h *harness) openStore() *lockbox.Store {
	h.t.Helper()
	st, err := h.app.openStore(h.store)
	if err != nil {
		h.t.Fatal(err)
	}
	return st
}

func (h *harness) generation() uint64 {
	h.t.Helper()
	b, err := os.ReadFile(h.store)
	if err != nil {
		h.t.Fatal(err)
	}
	hdr, err := lockbox.ParseHeader(b)
	if err != nil {
		h.t.Fatal(err)
	}
	return hdr.Generation
}

func (h *harness) pointer() string {
	h.t.Helper()
	b, err := os.ReadFile(h.app.pointerFile())
	if err != nil {
		return ""
	}
	return string(b)
}

func TestVersionAndHelp(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, arg := range []string{"--version", "-v", "v", "version"} {
		if code, out, errs := h.runRaw(arg); code != 0 || out != "macfit v"+programVersion+"\n" || errs != "" {
			t.Fatalf("%s: code %d stdout %q stderr %q", arg, code, out, errs)
		}
	}
	if code, out, _ := h.runRaw(); code != 1 || !strings.Contains(out, "store file: missing") {
		t.Fatalf("bare invocation must run st: code %d out %q", code, out)
	}
	if code, out, _ := h.run(); code != 1 || !strings.Contains(out, "store: "+h.store+" (flag)") {
		t.Fatalf("bare invocation with -s must run st on that store: code %d out %q", code, out)
	}
	if code, out, _ := h.runRaw("help"); code != 0 || !strings.Contains(out, "  key show") {
		t.Fatalf("help: code %d out %q", code, out)
	}
	if code, _, errs := h.run("bogus"); code != 2 || !strings.Contains(errs, "unknown command") {
		t.Fatalf("unknown command: code %d stderr %q", code, errs)
	}
	if code, _, errs := h.run("add", "--nope", "x"); code != 2 || !strings.Contains(errs, "usage") {
		t.Fatalf("unknown flag: code %d stderr %q", code, errs)
	}
}

func TestHelpLayoutMatchesTheOtherUtilities(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	for _, arg := range []string{"help", "-h", "-?", "--help", "h"} {
		code, out, _ := h.runRaw(arg)
		if code != 0 {
			t.Fatalf("%s: code %d", arg, code)
		}
		lines := strings.Split(out, "\n")
		if lines[0] != "macfit v"+programVersion {
			t.Fatalf("%s: first line %q", arg, lines[0])
		}
		if lines[1] != "Keep Mac config files in one encrypted store and restore them on any Mac" {
			t.Fatalf("%s: second line %q", arg, lines[1])
		}
		last := -1
		for _, section := range []string{"\nUsage\n", "\nCommands\n", "\nOptions\n"} {
			idx := strings.Index(out, section)
			if idx < 0 || idx < last {
				t.Fatalf("%s: section %q missing or out of order", arg, strings.TrimSpace(section))
			}
			last = idx
		}
		for _, want := range []string{"  -N, --new ", "  -h, -?, --help", "Store path order: -s, then MACFIT_STORE", "plan the restore, or write it with -f", "Print the pull plan; the default", "  render [-o DIR] [-a] [-f]", "  cat TARGET [-H HOST]", "  -o, --out DIR ", "  -a, --all ", "  st ", "  set TARGET [flags]", "  -g, --global ", "  -M, --mode MODE ", "  -m, --message TEXT ", "  log [TARGET...] [-H HOST]", "  show SAVE [-V]", "  restore SAVE TARGET... [-H HOST]", "  purge TARGET [-H HOST]", "  merge COPY [-k KEY=this|other]...", "  -k, --keep KEY=this|other ", "  -F, --from WHICH ", "  -S, --sort FIELD ", "  ls [-S FIELD]", "register live files for this Mac", "status of the store, key, last save, writer version, update, and drift"} {
			if !strings.Contains(out, want) {
				t.Fatalf("%s: help lacks %q", arg, want)
			}
		}
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled and color.Set256
func TestHelpHeaderAndHeadingsAreColoredLikeSkout(t *testing.T) {
	h := newHarness(t)
	plain := color.ClearCode(usage())
	defer color.SetEnabled(true)()
	defer color.Set256(true)()
	_, out, _ := h.runRaw("help")
	lines := strings.Split(out, "\n")
	if lines[0] != color.Heading("macfit")+" v"+programVersion {
		t.Fatalf("first line %q", lines[0])
	}
	if lines[1] != color.Gra5("Keep Mac config files in one encrypted store and restore them on any Mac") {
		t.Fatalf("second line %q", lines[1])
	}
	if lines[2] != color.Gra4("github.com/queone/macfit") {
		t.Fatalf("third line %q", lines[2])
	}
	for _, name := range []string{"Usage", "Commands", "Options"} {
		if !strings.Contains(out, "\n"+color.Heading(name)+"\n") {
			t.Fatalf("heading %s is not bold white: %q", name, out)
		}
	}
	if color.ClearCode(out) != plain {
		t.Fatal("stripping escapes does not yield the plain help")
	}
	restore := color.SetEnabled(false)
	_, out, _ = h.runRaw("help")
	restore()
	if strings.Contains(out, "\x1b[") || out != plain {
		t.Fatalf("color disabled: %q", out)
	}
}

// The root README points readers to the help instead of copying it, so the
// two can never drift apart.
func TestReadmePointsToHelpWithoutACopy(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	readme := string(b)
	if !strings.Contains(readme, "Run `macfit -h` for the full help") {
		t.Error("README lacks the line pointing to macfit -h")
	}
	for line := range strings.SplitSeq(readme, "\n") {
		if helpCopyLine(line) {
			t.Errorf("README carries a copy of the help: %q", line)
		}
	}
}

// helpCopyLine reports whether a README line comes from the help: the header,
// which starts with "macfit v" and a digit, or the version option's row. An
// example such as "macfit version" is neither.
func helpCopyLine(line string) bool {
	rest, header := strings.CutPrefix(line, "macfit v")
	header = header && rest != "" && rest[0] >= '0' && rest[0] <= '9'
	return header || strings.Contains(line, "Print macfit v")
}

func TestHelpCopyLineTellsAHelpLineFromAnExample(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		line string
		want bool
	}{
		{"macfit v1.9.0", true},
		{"  -v, --version     Print macfit v1.9.0 and exit", true},
		{"macfit version", false},
		{"macfit validate", false},
		{"macfit init -N -s ~/data/etc/macfit.store", false},
		{"macfit v", false},
		{"", false},
	} {
		if got := helpCopyLine(tc.line); got != tc.want {
			t.Errorf("helpCopyLine(%q) = %v, want %v", tc.line, got, tc.want)
		}
	}
}

func TestPlatformGuard(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.app.goos = "linux"
	for _, verb := range []string{"init", "st", "add", "set", "rm", "ls", "push", "pull", "diff", "key", "render", "cat"} {
		code, _, errs := h.run(verb)
		if code != 1 || !strings.Contains(errs, "macfit supports macOS only") {
			t.Fatalf("%s on linux: code %d stderr %q", verb, code, errs)
		}
	}
	if code, _, _ := h.runRaw("--version"); code != 0 {
		t.Fatalf("--version on linux: code %d", code)
	}
	if code, _, _ := h.runRaw("help"); code != 0 {
		t.Fatalf("help on linux: code %d", code)
	}
}

func TestStoreResolutionOrder(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	def := filepath.Join(h.home, ".local", "share", "macfit", "macfit.store")
	_, out, _ := h.runRaw("key", "show")
	if !strings.HasPrefix(out, "store: "+def+" (default)\n") {
		t.Fatalf("default: %q", out)
	}
	if err := os.MkdirAll(filepath.Dir(h.app.pointerFile()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(h.app.pointerFile(), []byte(filepath.Join(h.root, "pointed.store")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, out, _ = h.runRaw("key", "show")
	if !strings.HasPrefix(out, "store: "+filepath.Join(h.root, "pointed.store")+" (pointer)\n") {
		t.Fatalf("pointer: %q", out)
	}
	h.app.storeEnv = filepath.Join(h.root, "env.store")
	_, out, _ = h.runRaw("key", "show")
	if !strings.HasPrefix(out, "store: "+filepath.Join(h.root, "env.store")+" (env)\n") {
		t.Fatalf("env over pointer: %q", out)
	}
	_, out, _ = h.run("key", "show")
	if !strings.HasPrefix(out, "store: "+h.store+" (flag)\n") {
		t.Fatalf("flag over env: %q", out)
	}
}

func TestInitNewCreatesAndRefuses(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	code, out, errs := h.runRaw("init", "-N")
	if code != 0 || !strings.Contains(out, "store created at ") {
		t.Fatalf("default init -N: code %d out %q err %q", code, out, errs)
	}
	dir := filepath.Join(h.home, ".local", "share", "macfit")
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("default folder mode %o, want 700", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(dir, "macfit.store")); err != nil {
		t.Fatal("default store not created")
	}
	if h.pointer() != "" {
		t.Fatal("init -N at the default path must not write a pointer")
	}

	h.store = filepath.Join(h.root, "missing", "x.store")
	if _, errs := h.mustFail(1, "init", "-N"); !strings.Contains(errs, "does not exist") {
		t.Fatalf("missing parent: %q", errs)
	}
	if _, err := os.Stat(filepath.Join(h.root, "missing")); !os.IsNotExist(err) {
		t.Fatal("init -N created the missing parent")
	}

	h.store = filepath.Join(h.root, "synced", "macfit.store")
	out = h.mustRun("init", "-N")
	if !strings.Contains(out, "store path remembered in "+h.app.pointerFile()) {
		t.Fatalf("init -N -s: %q", out)
	}
	pinfo, err := os.Stat(h.app.pointerFile())
	if err != nil {
		t.Fatal(err)
	}
	if pinfo.Mode().Perm() != 0o600 || h.pointer() != h.store+"\n" {
		t.Fatalf("pointer mode %o content %q", pinfo.Mode().Perm(), h.pointer())
	}
	before, _ := os.ReadFile(h.store)
	if _, errs := h.mustFail(1, "init", "-N"); !strings.Contains(errs, "already exists") {
		t.Fatalf("init -N over existing: %q", errs)
	}
	after, _ := os.ReadFile(h.store)
	if !bytes.Equal(before, after) {
		t.Fatal("init -N over an existing store changed it")
	}
}

func TestInitUnlocksAndRemembers(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	if _, errs := h.mustFail(1, "init"); !strings.Contains(errs, "init -N") {
		t.Fatalf("init without store: %q", errs)
	}
	h.mustRun("init", "-N")
	var savedID string
	var savedKey []byte
	for id, k := range h.keys.Keys {
		savedID, savedKey = id, k
	}

	other := newHarness(t)
	other.store = h.store
	out := other.mustRun("init")
	if !strings.Contains(out, "saved to the login keychain") || !strings.Contains(out, "store path remembered") {
		t.Fatalf("other Mac init: %q", out)
	}
	if got := other.keys.Keys[savedID]; !bytes.Equal(got, savedKey) {
		t.Fatal("other Mac recovered a different key")
	}
	if code, _, errs := other.runRaw("ls"); code != 0 {
		t.Fatalf("ls through the pointer: code %d stderr %q", code, errs)
	}
	if out := other.mustRun("init"); !strings.Contains(out, "already unlocked") {
		t.Fatalf("init on an unlocked store: %q", out)
	}

	wrong := newHarness(t)
	wrong.store = h.store
	wrong.app.readSecret = func(string) ([]byte, error) { return []byte("nope"), nil }
	if _, errs := wrong.mustFail(1, "init"); !strings.Contains(errs, "wrong passphrase") {
		t.Fatalf("wrong passphrase: %q", errs)
	}
	if len(wrong.keys.Keys) != 0 || wrong.pointer() != "" {
		t.Fatal("wrong passphrase must save neither key nor pointer")
	}
	if _, errs := wrong.mustFail(1, "ls"); !strings.Contains(errs, "no key for") {
		t.Fatalf("ls without key: %q", errs)
	}
}

//gavel:serial changes the working folder with t.Chdir
func TestRelativeStoreFlagIsMadeAbsolute(t *testing.T) {
	h := newHarness(t)
	if err := os.MkdirAll(filepath.Join(h.root, "rel"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(h.root)
	if code, _, errs := h.runRaw("-s", "rel/macfit.store", "init", "-N"); code != 0 {
		t.Fatalf("relative -s: code %d stderr %q", code, errs)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(h.root, "rel"))
	got, _ := filepath.EvalSymlinks(filepath.Dir(strings.TrimSpace(h.pointer())))
	if got != want || !filepath.IsAbs(strings.TrimSpace(h.pointer())) {
		t.Fatalf("pointer holds %q, want a path under %q", h.pointer(), want)
	}
}

func TestInitRefusalsChangeNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.app.isTerminal = func() bool { return false }
	if _, errs := h.mustFail(1, "init", "-N"); !strings.Contains(errs, "init needs a terminal") {
		t.Fatalf("non-terminal: %q", errs)
	}
	h.app.isTerminal = func() bool { return true }
	answers := [][]byte{[]byte("one"), []byte("two")}
	h.app.readSecret = func(string) ([]byte, error) {
		a := answers[0]
		answers = answers[1:]
		return a, nil
	}
	if _, errs := h.mustFail(1, "init", "-N"); !strings.Contains(errs, "do not match") {
		t.Fatalf("mismatch: %q", errs)
	}
	h.app.readSecret = func(string) ([]byte, error) { return []byte("  "), nil }
	if _, errs := h.mustFail(1, "init", "-N"); !strings.Contains(errs, "must not be empty") {
		t.Fatalf("empty: %q", errs)
	}
	if _, err := os.Stat(h.store); !os.IsNotExist(err) {
		t.Fatal("a refused init wrote a store")
	}
	if h.pointer() != "" {
		t.Fatal("a refused init wrote a pointer")
	}
}

func TestAddPushDiffPullRoundTrip(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	rel := ".config/git/config"
	live := h.write(rel, "[user]\n\tname = a\n", 0o600)
	const target = "$XDG_CONFIG_HOME/git/config"

	out := h.mustRun("add", live)
	if out != line("added", target+" (mode 0600, host a)") {
		t.Fatalf("add: %q", out)
	}
	out = h.mustRun("ls")
	if !strings.Contains(out, target) || !strings.Contains(out, "0600") {
		t.Fatalf("ls: %q", out)
	}
	if out := h.mustRun("diff"); out != "= "+target+"\n" {
		t.Fatalf("diff clean: %q", out)
	}
	if out := h.mustRun("push"); out != line("unchanged", target) {
		t.Fatalf("push unchanged: %q", out)
	}

	h.write(rel, "[user]\n\tname = b\n", 0o600)
	out, _ = h.mustFail(1, "diff")
	if out != "M "+target+"\n" {
		t.Fatalf("diff modified: %q", out)
	}
	out, _ = h.mustFail(1, "diff", "-V")
	if !strings.Contains(out, "-\tname = a") || !strings.Contains(out, "+\tname = b") || !strings.Contains(out, "@@ -1,2 +1,2 @@") {
		t.Fatalf("diff -V: %q", out)
	}
	if out := h.mustRun("push"); out != line("updated", target) {
		t.Fatalf("push updated: %q", out)
	}
	st := h.openStore()
	entries, _ := st.Entries()
	if n, _ := st.VersionCount(entries[0].ID); n != 2 {
		t.Fatalf("versions after second push: %d, want 2", n)
	}
	st.Close()
	if out := h.mustRun("push"); out != line("unchanged", target) {
		t.Fatalf("push after update: %q", out)
	}

	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	if out, _ := h.mustFail(1, "diff"); out != "? "+target+"\n" {
		t.Fatalf("diff missing: %q", out)
	}
	if out := h.mustRun("push"); out != line("missing", target) {
		t.Fatalf("push missing: %q", out)
	}
	if out := h.mustRun("pull"); out != line("would write", target) {
		t.Fatalf("pull plan: %q", out)
	}
	if _, err := os.Stat(live); !os.IsNotExist(err) {
		t.Fatal("pull without -f wrote the file")
	}
	if out := h.mustRun("pull", "-f"); out != line("restored", target) {
		t.Fatalf("pull -f: %q", out)
	}
	if got := h.read(rel); got != "[user]\n\tname = b\n" {
		t.Fatalf("restored content %q", got)
	}
	if m := h.mode(rel); m != 0o600 {
		t.Fatalf("restored mode %o", m)
	}

	if err := os.RemoveAll(filepath.Join(h.home, ".config", "git")); err != nil {
		t.Fatal(err)
	}
	h.mustRun("pull", "-f")
	dirInfo, err := os.Stat(filepath.Join(h.home, ".config", "git"))
	if err != nil {
		t.Fatal(err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("parent of a 0600 entry created with mode %o, want 700", dirInfo.Mode().Perm())
	}

	h.write(rel, "local edit\n", 0o600)
	if out := h.mustRun("pull"); out != line("would overwrite", target) {
		t.Fatalf("pull plan on a differing file: %q", out)
	}
	if out := h.mustRun("pull", "-n", "-f"); out != line("would overwrite", target) {
		t.Fatalf("pull -n -f: %q", out)
	}
	if got := h.read(rel); got != "local edit\n" {
		t.Fatal("a plan wrote the file")
	}
	if out := h.mustRun("pull", "-f"); out != line("restored", target) {
		t.Fatalf("pull force: %q", out)
	}
	if got := h.read(rel); got != "[user]\n\tname = b\n" {
		t.Fatalf("forced content %q", got)
	}

	os.Chmod(live, 0o644)
	if out, _ := h.mustFail(1, "diff"); !strings.Contains(out, "M "+target+" (mode 0600 in store, 0644 live)") {
		t.Fatalf("diff mode: %q", out)
	}
	h.mustRun("push")
	if out := h.mustRun("diff"); out != "= "+target+"\n" {
		t.Fatalf("diff after mode push: %q", out)
	}

	if out := h.mustRun("rm", target); out != "removed "+target+", host a\n" {
		t.Fatalf("rm: %q", out)
	}
	if out := h.mustRun("diff"); out != "" {
		t.Fatalf("diff after rm: %q", out)
	}
	if _, errs := h.mustFail(1, "rm", target); !strings.Contains(errs, "not registered") {
		t.Fatalf("rm again: %q", errs)
	}
}

func TestAddSeveralFilesInOneRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	a := h.write(".bash_logout", "a\n", 0o644)
	b := h.write(".bashrc", "b\n", 0o644)
	c := h.write(".profile", "c\n", 0o600)
	gen := h.generation()
	out := h.mustRun("add", a, b, c)
	for _, want := range []string{line("added", "~/.bash_logout (mode 0644, host a)"), line("added", "~/.bashrc (mode 0644, host a)"), line("added", "~/.profile (mode 0600, host a)")} {
		if !strings.Contains(out, want) {
			t.Fatalf("multi add lacks %q: %q", want, out)
		}
	}
	if h.generation() != gen+1 {
		t.Fatalf("generation advanced by %d, want 1", h.generation()-gen)
	}
	d := h.write(".vimrc", "d\n", 0o644)
	e := h.write(".gitignore", "e\n", 0o644)
	gen = h.generation()
	out, errs := h.mustFail(1, "add", d, filepath.Join(h.home, "missing"), e)
	if !strings.Contains(out, line("added", "~/.vimrc (mode 0644, host a)")) || !strings.Contains(out, line("added", "~/.gitignore (mode 0644, host a)")) || !strings.Contains(errs, "missing") {
		t.Fatalf("partial add: out %q err %q", out, errs)
	}
	if h.generation() != gen+1 {
		t.Fatal("partial add must still save once")
	}
	if out := h.mustRun("ls"); strings.Count(out, "\n") != 6 {
		t.Fatalf("ls after adds: %q", out)
	}
}

func TestAddRefusesDuplicatesAndNonFiles(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "x\n", 0o644)
	h.mustRun("add", live)
	_, errs := h.mustFail(1, "add", live)
	if !strings.Contains(errs, "already registered") || !strings.Contains(errs, "macfit push") {
		t.Fatalf("duplicate add: %q", errs)
	}
	if _, errs := h.mustFail(1, "add", filepath.Join(h.home, ".config")); !strings.Contains(errs, "not a regular file") {
		t.Fatalf("directory add: %q", errs)
	}
	link := filepath.Join(h.home, ".link")
	if err := os.Symlink(live, link); err != nil {
		t.Fatal(err)
	}
	if _, errs := h.mustFail(1, "add", link); !strings.Contains(errs, "not a regular file") {
		t.Fatalf("symlink add: %q", errs)
	}
	if _, errs := h.mustFail(1, "add", filepath.Join(h.home, "missing")); errs == "" {
		t.Fatal("missing file add must fail")
	}
	if out := h.mustRun("add", live, "-H", "b"); out != line("added", "~/.bashrc (mode 0644, host b)") {
		t.Fatalf("host-bound add: %q", out)
	}
	cfg := h.write(".config/git/config", "c\n", 0o644)
	if out := h.mustRun("add", cfg, "-l"); out != line("added", "~/.config/git/config (mode 0644, host a)") {
		t.Fatalf("literal add: %q", out)
	}
	if out := h.mustRun("push", cfg); out != line("unchanged", "~/.config/git/config") {
		t.Fatalf("push by live path of a literal entry: %q", out)
	}
	if _, errs := h.mustFail(1, "push", "~/nothing"); !strings.Contains(errs, "not registered") {
		t.Fatalf("push unknown target: %q", errs)
	}
}

func TestPullRefusesSymlink(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "real\n", 0o644)
	h.mustRun("add", live)
	other := h.write("elsewhere", "other\n", 0o644)
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, live); err != nil {
		t.Fatal(err)
	}
	out, _ := h.mustFail(1, "pull", "-f")
	if out != line("symlink", "~/.bashrc (refusing to write through a link)") {
		t.Fatalf("pull -f onto symlink: %q", out)
	}
	if out := h.mustRun("pull"); out != line("symlink", "~/.bashrc (refusing to write through a link)") {
		t.Fatalf("pull plan onto symlink: %q", out)
	}
	info, err := os.Lstat(live)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("symlink was replaced")
	}
	if got := h.read("elsewhere"); got != "other\n" {
		t.Fatal("symlink target was written through")
	}
}

func TestHostBoundEntriesWinOnTheirHost(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "shared\n", 0o644)
	h.mustRun("add", live, "-g")
	h.write(".bashrc", "for a\n", 0o644)
	h.mustRun("add", live, "-H", "a")
	h.write(".bashrc", "for b\n", 0o644)
	h.mustRun("add", live, "-H", "b")

	os.Remove(live)
	h.mustRun("pull", "-f")
	if got := h.read(".bashrc"); got != "for a\n" {
		t.Fatalf("host a pulled %q", got)
	}
	if out := h.mustRun("diff"); out != "= ~/.bashrc\n" {
		t.Fatalf("host a diff: %q", out)
	}

	h.app.host = "c"
	os.Remove(live)
	h.mustRun("pull", "-f")
	if got := h.read(".bashrc"); got != "shared\n" {
		t.Fatalf("host c pulled %q", got)
	}
	h.app.host = "a"
	if out, _ := h.mustFail(1, "diff"); out != "M ~/.bashrc\n" {
		t.Fatalf("host a diff against shared content: %q", out)
	}

	out := h.mustRun("ls")
	if strings.Count(out, "~/.bashrc") != 3 {
		t.Fatalf("ls must list every variant: %q", out)
	}
	if out := h.mustRun("rm", live); out != "removed ~/.bashrc, host a\n" {
		t.Fatalf("rm picks this host's entry: %q", out)
	}
	if out := h.mustRun("rm", live, "-H", "b"); out != "removed ~/.bashrc, host b\n" {
		t.Fatalf("rm -H: %q", out)
	}
	if out := h.mustRun("rm", live); out != "removed ~/.bashrc\n" {
		t.Fatalf("rm falls back to the unbound entry: %q", out)
	}
}

func TestConflictCopyWarning(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	for _, n := range []string{"macfit 2.store", "macfit (1).store"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(h.store), n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, _, errs := h.run("ls")
	for _, n := range []string{"macfit 2.store", "macfit (1).store"} {
		if !strings.Contains(errs, "warning: sync conflict copy "+filepath.Join(filepath.Dir(h.store), n)+" cannot be read: ") {
			t.Fatalf("warning for %s: %q", n, errs)
		}
	}
	if strings.Contains(errs, "merge") {
		t.Fatalf("warning: %q", errs)
	}
}

// outcomeFixture builds a store with one identical, one differing, one
// missing, and one symlinked live file, plus one file with a mode change.
func outcomeFixture(h *harness) {
	h.mustRun("init", "-N")
	same := h.write(".profile", "same\n", 0o644)
	changed := h.write(".bashrc", "one\n", 0o644)
	gone := h.write(".vimrc", "gone\n", 0o644)
	linked := h.write(".zshrc", "linked\n", 0o644)
	h.mustRun("add", same, changed, gone, linked)
	h.write(".bashrc", "two\n", 0o644)
	os.Remove(gone)
	other := h.write("elsewhere", "other\n", 0o644)
	os.Remove(linked)
	if err := os.Symlink(other, linked); err != nil {
		h.t.Fatal(err)
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestStatusLinesAreColoredByOutcome(t *testing.T) {
	h := newHarness(t)
	outcomeFixture(h)
	defer color.SetEnabled(true)()
	wantColor := map[string]func(any) string{
		"=": color.Gra5, "unchanged": color.Gra5,
		"M": color.Yel5, "would overwrite": color.Yel5, "missing": color.Yel5,
		"?":           color.Org5,
		"would write": color.Grn5, "restored": color.Grn5, "added": color.Grn5, "updated": color.Grn5,
		"symlink": color.Red5,
	}
	seen := map[string]bool{}
	check := func(out string) {
		for l := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
			plain := color.ClearCode(l)
			if plain == "" {
				continue
			}
			word := strings.TrimSpace(plain[:min(len(plain), statusWidth)])
			if plain[0] == '=' || plain[0] == 'M' || plain[0] == '?' {
				word = plain[:1]
			}
			paintFn, known := wantColor[word]
			if !known {
				continue
			}
			if l != paintFn(plain) {
				t.Fatalf("line %q is not colored as %q should be", l, word)
			}
			seen[word] = true
		}
	}
	_, out, _ := h.run("diff")
	check(out)
	_, out, _ = h.run("pull")
	check(out)
	_, out, _ = h.run("push")
	check(out)
	_, out, _ = h.run("pull", "-f")
	check(out)
	extra := h.write(".extra", "x\n", 0o644)
	_, out, _ = h.run("add", extra)
	check(out)
	for word := range wantColor {
		if !seen[word] {
			t.Fatalf("outcome %q never appeared in the fixture output", word)
		}
	}

	restore := color.SetEnabled(false)
	defer restore()
	for _, args := range [][]string{{"diff"}, {"pull"}, {"push"}} {
		if _, out, _ := h.run(args...); strings.Contains(out, "\x1b[") {
			t.Fatalf("%v with color disabled: %q", args, out)
		}
	}
}

func TestStatusWordsArePaddedToOneColumn(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	outcomeFixture(h)
	for _, args := range [][]string{{"pull"}, {"push"}} {
		_, out, _ := h.run(args...)
		for l := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
			if len(l) <= statusWidth || l[statusWidth-1] != ' ' || l[statusWidth-2] != ' ' || l[statusWidth] != '~' {
				t.Fatalf("%v: target does not start at column %d: %q", args, statusWidth, l)
			}
		}
	}
	if statusWidth != len("would overwrite")+2 {
		t.Fatalf("statusWidth %d", statusWidth)
	}
	_, out, _ := h.run("diff")
	for l := range strings.SplitSeq(strings.TrimSuffix(out, "\n"), "\n") {
		if len(l) < 3 || l[1] != ' ' || l[2] != '~' {
			t.Fatalf("diff marker line %q", l)
		}
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestDiffBlockIsQuietAndSetOff(t *testing.T) {
	h := newHarness(t)
	h.mustRun("init", "-N")
	same := h.write(".profile", "same\n", 0o644)
	changed := h.write(".bashrc", "a\nb\nc\n", 0o644)
	h.mustRun("add", same, changed)
	h.write(".bashrc", "a\nx\nc\n", 0o644)

	restore := color.SetEnabled(false)
	_, plain, _ := h.run("diff", "-V")
	restore()
	want := "M ~/.bashrc\n" +
		"\n" +
		"--- ~/.bashrc (store)\n" +
		"+++ " + filepath.Join(h.home, ".bashrc") + " (live)\n" +
		"@@ -1,3 +1,3 @@\n" +
		" a\n" +
		"-b\n" +
		"+x\n" +
		" c\n" +
		"\n" +
		"= ~/.profile\n"
	if plain != want {
		t.Fatalf("plain diff -V\n got %q\nwant %q", plain, want)
	}

	defer color.SetEnabled(true)()
	_, out, _ := h.run("diff", "-V")
	if color.ClearCode(out) != plain {
		t.Fatal("colored diff -V does not strip to the plain output")
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	expect := map[int]func(any) string{2: color.Gra4, 3: color.Gra4, 4: color.Gra4, 5: color.Gra5, 6: color.Yel8, 7: color.Yel8, 8: color.Gra5, 10: color.Gra5}
	for i, paintFn := range expect {
		if lines[i] != paintFn(color.ClearCode(lines[i])) {
			t.Fatalf("diff line %d %q has the wrong color", i, lines[i])
		}
	}
}

func TestPullPlansByDefaultAndWritesWithForce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	outcomeFixture(h)
	want := line("unchanged", "~/.profile") + line("would overwrite", "~/.bashrc") +
		line("would write", "~/.vimrc") + line("symlink", "~/.zshrc (refusing to write through a link)")
	sortLines := func(s string) string {
		ls := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
		sort.Strings(ls)
		return strings.Join(ls, "\n") + "\n"
	}
	for _, args := range [][]string{{"pull"}, {"pull", "-n"}, {"pull", "-n", "-f"}} {
		code, out, _ := h.run(args...)
		if code != 0 || sortLines(out) != sortLines(want) {
			t.Fatalf("%v: code %d out %q", args, code, out)
		}
	}
	if h.read(".bashrc") != "two\n" {
		t.Fatal("a plan overwrote .bashrc")
	}
	if _, err := os.Stat(filepath.Join(h.home, ".vimrc")); !os.IsNotExist(err) {
		t.Fatal("a plan wrote .vimrc")
	}

	code, out, _ := h.run("pull", "-f")
	wantWrite := line("unchanged", "~/.profile") + line("restored", "~/.bashrc") +
		line("restored", "~/.vimrc") + line("symlink", "~/.zshrc (refusing to write through a link)")
	if code != 1 || sortLines(out) != sortLines(wantWrite) {
		t.Fatalf("pull -f: code %d out %q", code, out)
	}
	if h.read(".bashrc") != "one\n" || h.read(".vimrc") != "gone\n" {
		t.Fatal("pull -f did not restore the files")
	}
	if h.mode(".vimrc") != 0o644 {
		t.Fatalf("restored mode %o", h.mode(".vimrc"))
	}
	h.mustRun("rm", "~/.zshrc")
	if code, _, _ := h.run("pull", "-f"); code != 0 {
		t.Fatalf("pull -f without a refusal: code %d", code)
	}
}

func TestUnifiedDiff(t *testing.T) {
	t.Parallel()
	got := unifiedDiff("s", "l", []byte("a\nb\nc\n"), []byte("a\nx\nc\nd\n"))
	want := "--- s\n+++ l\n@@ -1,3 +1,4 @@\n a\n-b\n+x\n c\n+d\n"
	if got != want {
		t.Fatalf("diff\n got %q\nwant %q", got, want)
	}
	if got := unifiedDiff("s", "l", nil, []byte("new\n")); !strings.Contains(got, "+new\n") {
		t.Fatalf("empty store side: %q", got)
	}
}

func TestParseArgs(t *testing.T) {
	t.Parallel()
	specs := []flagSpec{{"-H", "--host", true}, {"-l", "--literal", false}}
	flags, pos, err := parseArgs([]string{"a", "-H", "np10", "--literal", "b", "--", "-c"}, specs)
	if err != nil || flags["--host"] != "np10" || flags["--literal"] != "true" || strings.Join(pos, ",") != "a,b,-c" {
		t.Fatalf("parse: %v %v %v", flags, pos, err)
	}
	if _, _, err := parseArgs([]string{"--host"}, specs); err == nil {
		t.Fatal("missing value accepted")
	}
	if _, _, err := parseArgs([]string{"--literal=x"}, specs); err == nil {
		t.Fatal("value on a boolean flag accepted")
	}
	flags, _, _ = parseArgs([]string{"--host=x"}, specs)
	if flags["--host"] != "x" {
		t.Fatalf("inline value: %v", flags)
	}
}

func TestStoreEnvironmentAndFlagErrors(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.app.storeEnv = filepath.Join(h.root, "synced", "env.store")
	if code, out, errs := h.runRaw("init", "-N"); code != 0 || !strings.Contains(out, "env.store") || strings.Contains(out, "remembered") {
		t.Fatalf("MACFIT_STORE: code %d out %q err %q", code, out, errs)
	}
	h.app.storeEnv = ""
	if code, _, errs := h.runRaw("ls"); code != 1 || !strings.Contains(errs, filepath.Join(".local", "share", "macfit", "macfit.store")) {
		t.Fatalf("default store path: code %d err %q", code, errs)
	}
	if code, _, _ := h.runRaw("ls", "--store"); code != 2 {
		t.Fatalf("--store without value: code %d", code)
	}
	if code, _, _ := h.run("init", "-N", "extra"); code != 2 {
		t.Fatalf("init with positional: code %d", code)
	}
}

func TestEmptyFileRoundTrip(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".hushlogin", "", 0o644)
	if out := h.mustRun("add", live); out != line("added", "~/.hushlogin (mode 0644, host a)") {
		t.Fatalf("add empty: %q", out)
	}
	if out := h.mustRun("diff"); out != "= ~/.hushlogin\n" {
		t.Fatalf("diff empty: %q", out)
	}
	if err := os.Remove(live); err != nil {
		t.Fatal(err)
	}
	if out := h.mustRun("pull", "-f"); out != line("restored", "~/.hushlogin") {
		t.Fatalf("pull empty: %q", out)
	}
	if got := h.read(".hushlogin"); got != "" {
		t.Fatalf("restored empty file holds %q", got)
	}
	if out := h.mustRun("push"); out != line("unchanged", "~/.hushlogin") {
		t.Fatalf("push empty: %q", out)
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestStatusScreen(t *testing.T) {
	h := newHarness(t)
	h.mustRun("init", "-N")
	same := h.write(".profile", "same\n", 0o644)
	changed := h.write(".bashrc", "one\n", 0o644)
	other := h.write(".vimrc", "elsewhere\n", 0o644)
	h.mustRun("add", same, changed)
	h.mustRun("add", other, "-H", "other")
	h.write(".bashrc", "two\n", 0o644)
	info, err := os.Stat(h.store)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := h.mustFail(1, "st")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	want := []string{
		"checked: 2026-09-23 17:55:02",
		"store: " + h.store + " (flag)",
		"remembered: " + h.app.pointerFile() + " -> " + h.store,
		fmt.Sprintf("store file: present, %d bytes, generation %d, modified %s", info.Size(), h.generation(), info.ModTime().Local().Format(time.DateTime)),
		"key id: ",
		"login keychain: present",
		"store opens: yes",
		"host: a",
		"entries: 3 total, 2 for this Mac",
		"conflict copies: none",
		fmt.Sprintf("last save here: in store (generation %d, 2026-09-23 17:55:02)", h.generation()),
		"written by: " + thisVersion,
		"update: skipped (no network in tests)",
		"drift: differs 1, missing 0",
		"  differs  ~/.bashrc",
	}
	if len(lines) != len(want) {
		t.Fatalf("st printed %d lines, want %d:\n%s", len(lines), len(want), out)
	}
	for i, w := range want {
		if i == 4 {
			if !strings.HasPrefix(lines[i], w) || len(lines[i]) != len(w)+32 {
				t.Fatalf("line %d %q, want a 32-hex key id", i, lines[i])
			}
			continue
		}
		if lines[i] != w {
			t.Fatalf("line %d %q, want %q", i, lines[i], w)
		}
	}

	plain := out
	defer color.SetEnabled(true)()
	_, out, _ = h.run("st")
	if color.ClearCode(out) != plain {
		t.Fatal("colored st does not strip to the plain screen")
	}
	colored := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if colored[0] != "checked: "+color.Gra4("2026-09-23 17:55:02") {
		t.Fatalf("checked value not grey: %q", colored[0])
	}
	if colored[1] != "store: "+color.Gra4(h.store+" (flag)") {
		t.Fatalf("store value not grey: %q", colored[1])
	}
	if colored[6] != "store opens: "+color.Grn5("yes") {
		t.Fatalf("store opens not green: %q", colored[6])
	}
	if want := "last save here: " + color.Grn5(fmt.Sprintf("in store (generation %d, 2026-09-23 17:55:02)", h.generation())); colored[10] != want {
		t.Fatalf("colored last save line: %q", colored[10])
	}
	if colored[11] != "written by: "+color.Gra4(thisVersion) {
		t.Fatalf("colored written-by line: %q", colored[11])
	}
	if colored[13] != "drift: "+color.Red5("differs 1, missing 0") {
		t.Fatalf("colored drift line: %q", colored[13])
	}
	if colored[14] != color.Yel5("  differs  ~/.bashrc") {
		t.Fatalf("colored differs line: %q", colored[14])
	}
	restore := color.SetEnabled(false)
	defer restore()

	copyPath := filepath.Join(filepath.Dir(h.store), "macfit 2.store")
	if err := os.WriteFile(copyPath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := h.mustFail(1, "st"); !strings.Contains(out, "conflict copies: "+copyPath+"\n") {
		t.Fatalf("conflict copy line: %q", out)
	}
	color.SetEnabled(true)
	if _, out, _ := h.run("st"); !strings.Contains(out, "conflict copies: "+color.Yel5(copyPath)+"\n") {
		t.Fatalf("conflict copy not yellow: %q", out)
	}
	color.SetEnabled(false)
	os.Remove(copyPath)

	saved := h.keys.Keys
	h.keys.Keys = map[string][]byte{}
	out, _ = h.mustFail(1, "st")
	for _, w := range []string{"login keychain: missing", "store opens: no (key missing)", "host: a", "entries: unknown", "conflict copies: none", "last save here: unknown", "drift: unknown"} {
		if !strings.Contains(out, w+"\n") {
			t.Fatalf("st without key lacks %q: %q", w, out)
		}
	}
	color.SetEnabled(true)
	if _, out, _ := h.run("st"); !strings.Contains(out, "store opens: "+color.Red5("no (key missing)")+"\n") {
		t.Fatalf("store opens not red: %q", out)
	}
	color.SetEnabled(false)
	h.keys.Keys = saved

	fresh := newHarness(t)
	out, _ = fresh.mustFail(1, "st")
	for _, w := range []string{"remembered: none", "store file: missing", "key id: unknown", "login keychain: unknown", "store opens: no (store file missing)", "entries: unknown", "last save here: unknown", "written by: unknown", "update: skipped (no network in tests)", "drift: unknown"} {
		if !strings.Contains(out, w+"\n") {
			t.Fatalf("st without store lacks %q: %q", w, out)
		}
	}
	if code, _, _ := h.run("st", "extra"); code != 2 {
		t.Fatalf("st with an argument: code %d", code)
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestStatusDriftAgreesWithDiff(t *testing.T) {
	h := newHarness(t)
	outcomeFixture(h)
	_, diffOut, _ := h.run("diff")
	targets := map[byte][]string{}
	for l := range strings.SplitSeq(strings.TrimSuffix(diffOut, "\n"), "\n") {
		target, _, _ := strings.Cut(l[2:], " (")
		targets[l[0]] = append(targets[l[0]], target)
	}
	if len(targets['M']) < 2 || len(targets['?']) == 0 {
		t.Fatalf("fixture must yield a symlink counted as M and a missing file: %q", diffOut)
	}
	verdict := fmt.Sprintf("differs %d, missing %d", len(targets['M']), len(targets['?']))
	var want strings.Builder
	want.WriteString("drift: " + verdict + "\n")
	for _, k := range []struct {
		mark byte
		word string
	}{{'?', "missing"}, {'M', "differs"}} {
		sort.Strings(targets[k.mark])
		for _, target := range targets[k.mark] {
			want.WriteString("  " + k.word + "  " + target + "\n")
		}
	}
	if out, _ := h.mustFail(1, "st"); !strings.HasSuffix(out, want.String()) {
		t.Fatalf("st drift %q not at the end of %q", want.String(), out)
	}
	defer color.SetEnabled(true)()
	_, out, _ := h.run("st")
	if !strings.Contains(out, "drift: "+color.Red5(verdict)+"\n") {
		t.Fatalf("drift verdict not red: %q", out)
	}
	if !strings.Contains(out, color.Org5("  missing  "+targets['?'][0])+"\n") {
		t.Fatalf("missing line not orange: %q", out)
	}
	os.Remove(filepath.Join(h.home, ".zshrc"))
	h.mustRun("rm", "~/.zshrc")
	h.mustRun("pull", "-f")
	restore := color.SetEnabled(false)
	defer restore()
	if out := h.mustRun("st"); !strings.Contains(out, "drift: none\n") {
		t.Fatalf("clean st: %q", out)
	}
	color.SetEnabled(true)
	if _, out, _ := h.run("st"); !strings.Contains(out, "drift: "+color.Grn5("none")+"\n") {
		t.Fatalf("clean st not green: %q", out)
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestStatusDriftListStopsAtCap(t *testing.T) {
	h := newHarness(t)
	h.mustRun("init", "-N")
	var paths []string
	for i := range driftListCap + 2 {
		paths = append(paths, h.write(fmt.Sprintf(".rc%02d", i), "one\n", 0o644))
	}
	gone := h.write(".zz-gone", "gone\n", 0o644)
	h.mustRun(append([]string{"add", gone}, paths...)...)
	for _, p := range paths {
		h.write(filepath.Base(p), "two\n", 0o644)
	}
	os.Remove(gone)
	out, _ := h.mustFail(1, "st")
	var want strings.Builder
	want.WriteString("drift: differs 12, missing 1\n  missing  ~/.zz-gone\n")
	for i := range driftListCap - 1 {
		want.WriteString(fmt.Sprintf("  differs  ~/.rc%02d\n", i))
	}
	want.WriteString("           3 more; run `macfit diff` for the full list\n")
	if !strings.HasSuffix(out, want.String()) {
		t.Fatalf("capped drift list:\n%s\nwant suffix:\n%s", out, want.String())
	}
	defer color.SetEnabled(true)()
	if _, out, _ := h.run("st"); !strings.HasSuffix(out, color.Gra4("           3 more; run `macfit diff` for the full list")+"\n") {
		t.Fatalf("overflow hint not grey: %q", out)
	}
}

//gavel:serial sets HOME and NO_UPDATE_CHECK with t.Setenv and switches gkit's color state
func TestStatusUpdateLine(t *testing.T) {
	h := newHarness(t)
	h.mustRun("init", "-N")
	install := "run go install github.com/queone/macfit/cmd/macfit@v99.0.0"
	cases := []struct {
		name   string
		result update.Result
		err    error
		want   string
		yellow bool
	}{
		{"newer", update.Result{Latest: "v99.0.0", Available: true, CheckedAt: testNow}, nil, "v99.0.0 available; " + install, true},
		{"current", update.Result{Current: thisVersion, Latest: thisVersion, CheckedAt: testNow}, nil, "none (" + thisVersion + " is the latest, checked 2026-09-23 17:55:02)", false},
		{"proxy lags the running version", update.Result{Current: thisVersion, Latest: "v1.0.0", CheckedAt: testNow}, nil, "none (checked 2026-09-23 17:55:02)", false},
		{"no release", update.Result{CheckedAt: testNow}, nil, "none (checked 2026-09-23 17:55:02)", false},
		{"skipped", update.Result{Skipped: "NO_UPDATE_CHECK is set"}, nil, "skipped (NO_UPDATE_CHECK is set)", false},
		{"failed", update.Result{}, errors.New("proxy timed out"), "unknown (proxy timed out)", false},
		{"cache write failed after a newer release", update.Result{Current: thisVersion, Latest: "v99.0.0", Available: true, CheckedAt: testNow}, errors.New("write update cache: disk full"), "v99.0.0 available; " + install, true},
		{"cache write failed after the running release", update.Result{Current: thisVersion, Latest: thisVersion, CheckedAt: testNow}, errors.New("write update cache: disk full"), "none (" + thisVersion + " is the latest, checked 2026-09-23 17:55:02)", false},
		{"failed request and cache write", update.Result{Current: thisVersion}, errors.Join(errors.New("proxy timed out"), errors.New("write update cache: disk full")), "unknown (proxy timed out; write update cache: disk full)", false},
		{"recent failure, no cache", update.Result{Skipped: update.SkippedRecentFailure}, nil, "unknown (recent check failed)", false},
		{"recent failure, cached", update.Result{Latest: "v99.0.0", Available: true, CheckedAt: testNow, FromCache: true, Skipped: update.SkippedRecentFailure}, nil, "v99.0.0 available; " + install, true},
		{"recent failure, cached older release", update.Result{Current: thisVersion, Latest: "v1.0.0", CheckedAt: testNow, FromCache: true, Skipped: update.SkippedRecentFailure}, nil, "none (checked 2026-09-23 17:55:02)", false},
	}
	for _, c := range cases {
		h.app.checkUpdate = func() (update.Result, error) { return c.result, c.err }
		code, out, _ := h.run("st")
		if code != 0 {
			t.Fatalf("%s: st exit %d, want 0: %q", c.name, code, out)
		}
		if !strings.Contains(out, "\nupdate: "+c.want+"\n") {
			t.Fatalf("%s: no update line %q in %q", c.name, c.want, out)
		}
		paint := color.Gra4
		if c.yellow {
			paint = color.Yel5
		}
		restore := color.SetEnabled(true)
		_, out, _ = h.run("st")
		want := "\nupdate: " + paint(c.want) + "\n"
		restore()
		if !strings.Contains(out, want) {
			t.Fatalf("%s: update line not colored as expected: %q", c.name, out)
		}
	}

	// The production check derives its cache folder from HOME; keep it in a temporary home.
	home := t.TempDir()
	t.Setenv("HOME", home)
	if dir, err := update.CacheDir(programName); err != nil || !strings.HasPrefix(dir, home+string(filepath.Separator)) {
		t.Fatalf("update cache folder %q (err %v) is not under the temporary home %q", dir, err, home)
	}
	t.Setenv("NO_UPDATE_CHECK", "1")
	h.app.checkUpdate = checkUpdate
	if out := h.mustRun("st"); !strings.Contains(out, "\nupdate: skipped (NO_UPDATE_CHECK is set)\n") {
		t.Fatalf("production check with NO_UPDATE_CHECK: %q", out)
	}
}

// setWriterVersion stamps v into the harness store as another macfit would.
func (h *harness) setWriterVersion(v string) {
	h.t.Helper()
	st := h.openStore()
	defer st.Close()
	if err := st.SetWriterVersion(v); err != nil {
		h.t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		h.t.Fatal(err)
	}
}

// writerVersion reads the harness store's recorded writer version.
func (h *harness) writerVersion() string {
	h.t.Helper()
	st := h.openStore()
	defer st.Close()
	v, err := st.WriterVersion()
	if err != nil {
		h.t.Fatal(err)
	}
	return v
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestWriterVersion(t *testing.T) {
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "one\n", 0o644)
	h.mustRun("add", live)
	if v := h.writerVersion(); v != thisVersion {
		t.Fatalf("writer version after add: %q, want %q", v, thisVersion)
	}

	h.setWriterVersion("v99.0.0")
	code, out, errs := h.run("diff")
	if code != 0 {
		t.Fatalf("diff on a clean store written by a newer macfit: exit %d: %q", code, out)
	}
	if want := "macfit: warning: macfit v99.0.0 last wrote this store, newer than this " + thisVersion +
		"; run go install github.com/queone/macfit/cmd/macfit@v99.0.0\n"; errs != want {
		t.Fatalf("diff stderr %q, want %q", errs, want)
	}
	newer := "v99.0.0, newer than this macfit (" + thisVersion + "); run go install github.com/queone/macfit/cmd/macfit@v99.0.0"
	if out := h.mustRun("st"); !strings.Contains(out, "\nwritten by: "+newer+"\n") {
		t.Fatalf("st written-by line: %q", out)
	}
	defer color.SetEnabled(true)()
	if _, out, _ := h.run("st"); !strings.Contains(out, "\nwritten by: "+color.Yel5(newer)+"\n") {
		t.Fatalf("newer writer not yellow: %q", out)
	}
	restore := color.SetEnabled(false)
	defer restore()

	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push")
	if v := h.writerVersion(); v != "v99.0.0" {
		t.Fatalf("an older macfit lowered the writer version to %q", v)
	}

	h.setWriterVersion("v0.0.1")
	h.write(".bashrc", "three\n", 0o644)
	h.mustRun("push")
	if v := h.writerVersion(); v != thisVersion {
		t.Fatalf("writer version after a newer macfit saved: %q, want %q", v, thisVersion)
	}
	if _, errs := h.mustFail(0, "diff"); errs != "" {
		t.Fatalf("diff warned about an older writer: %q", errs)
	}
}

func TestStatusWithoutWriterVersion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	key, err := lockbox.NewKey()
	if err != nil {
		t.Fatal(err)
	}
	id, err := lockbox.NewKeyID()
	if err != nil {
		t.Fatal(err)
	}
	hdr := lockbox.Header{KeyID: id}
	if err := hdr.WrapKey(key, []byte("pw"), testKDF); err != nil {
		t.Fatal(err)
	}
	st, err := lockbox.Create(h.store, hdr, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()
	if err := h.keys.Put(lockbox.KeyIDString(id), key); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := h.run("st"); !strings.Contains(out, "\nwritten by: none recorded\n") {
		t.Fatalf("st on a store no macfit stamped: %q", out)
	}
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestPushAndDiffRefuseSymlinks(t *testing.T) {
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "real\n", 0o644)
	h.mustRun("add", live)
	other := h.write("elsewhere", "other\n", 0o644)
	os.Remove(live)
	if err := os.Symlink(other, live); err != nil {
		t.Fatal(err)
	}
	out, _ := h.mustFail(1, "push")
	if out != line("symlink", "~/.bashrc (refusing to read through a link)") {
		t.Fatalf("push through symlink: %q", out)
	}
	st := h.openStore()
	entries, _ := st.Entries()
	if n, _ := st.VersionCount(entries[0].ID); n != 1 {
		t.Fatalf("push through a symlink stored a version: %d", n)
	}
	st.Close()
	if out, _ := h.mustFail(1, "diff"); out != "M ~/.bashrc (live is a symlink)\n" {
		t.Fatalf("diff on symlink: %q", out)
	}
	if out, _ := h.mustFail(1, "diff", "-V"); out != "M ~/.bashrc (live is a symlink)\n" {
		t.Fatalf("diff -V on symlink printed a block: %q", out)
	}
	defer color.SetEnabled(true)()
	if _, out, _ := h.run("push"); out != color.Red5(line("symlink", "~/.bashrc (refusing to read through a link)")[:len(line("symlink", "~/.bashrc (refusing to read through a link)"))-1])+"\n" {
		t.Fatalf("push symlink color: %q", out)
	}
	if _, out, _ := h.run("diff"); out != color.Yel5("M ~/.bashrc (live is a symlink)")+"\n" {
		t.Fatalf("diff symlink color: %q", out)
	}
}

// errReader makes readLine fail, proving a prompt was not reached.
func mustNotPrompt(t *testing.T) func(string) (string, error) {
	return func(string) (string, error) {
		t.Fatal("prompt reached unexpectedly")
		return "", errors.New("unreachable")
	}
}

// The help screen follows the shared standard: three header lines, then the
// sections the renderer accepts, with the standard rows left to the renderer.
func TestHelpDocFollowsTheStandard(t *testing.T) {
	t.Parallel()
	if err := helpDoc().Check(); err != nil {
		t.Fatal(err)
	}
}

func TestEverySaveRecordsTheCommand(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	check := func(want string) {
		t.Helper()
		rec := h.lastSave()
		if rec.Action != want || rec.Generation != h.generation() || len(rec.ID) != 32 || !rec.At.Equal(testNow) {
			t.Fatalf("record %+v, want action %q at generation %d", rec, want, h.generation())
		}
	}
	check("init")
	path := h.app.lastSaveFile(h.keyID())
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record file: %v %v", info, err)
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("record directory: %v %v", info, err)
	}
	if filepath.Dir(path) != filepath.Join(h.home, ".local", "state", "macfit") {
		t.Fatalf("record path %s", path)
	}

	h.mustRun("add", h.write(".bashrc", "SECRET-ONE\n", 0o644), h.write(".vimrc", "v\n", 0o644))
	check("add ~/.bashrc ~/.vimrc")
	h.mustRun("add", h.write(".profile", "p\n", 0o600), "-g")
	check("add ~/.profile -g")
	h.mustRun("add", h.write(".inputrc", "i\n", 0o644), "-H", "other")
	check("add ~/.inputrc -H other")
	h.mustRun("add", h.write(".config/git/config", "g\n", 0o644), "-l")
	check("add ~/.config/git/config -l")
	h.write(".bashrc", "SECRET-TWO\n", 0o644)
	h.mustRun("push")
	check("push ~/.bashrc")
	h.mustRun("rm", "~/.inputrc", "-H", "other")
	check("rm ~/.inputrc -H other")
	h.mustRun("rm", "~/.vimrc")
	check("rm ~/.vimrc")

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "SECRET") {
		t.Fatalf("record holds file contents: %s", b)
	}
	if _, errs := h.mustFail(0, "ls"); errs != "" {
		t.Fatalf("ls warned after this Mac's own saves: %q", errs)
	}
}

// lostSaveSetup pushes ~/.bashrc on Mac a, then replaces the store with a
// copy Mac b saved from a's starting generation. b pushed the same content
// with its own ownership, so a sees no drift but its save is gone.
func lostSaveSetup(t *testing.T) (*harness, lockbox.LastSave) {
	t.Helper()
	h := newHarness(t)
	h.mustRun("init", "-N")
	h.mustRun("add", h.write(".bashrc", "one\n", 0o644), h.write(".profile", "p\n", 0o644))
	base, err := os.ReadFile(h.store)
	if err != nil {
		t.Fatal(err)
	}
	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push", "~/.bashrc")
	lost := h.lastSave()
	if lost.Action != "push ~/.bashrc" {
		t.Fatalf("fixture record: %+v", lost)
	}
	h.replaceWithOtherMacSave(base, func(st *lockbox.Store) {
		e := entryNamed(t, st, "~/.bashrc")
		if _, err := st.AddVersion(e.ID, []byte("two\n"), "b"); err != nil {
			t.Fatal(err)
		}
		if err := st.SetOwner(e.ID, lockbox.Ownership{UID: 4242, GID: 4242, Owner: "b", Group: "b"}); err != nil {
			t.Fatal(err)
		}
	})
	if h.generation() != lost.Generation {
		t.Fatalf("fixture: store generation %d, lost save generation %d", h.generation(), lost.Generation)
	}
	return h, lost
}

func lostWarning(rec lockbox.LastSave) string {
	return fmt.Sprintf("macfit: warning: this Mac's last save (%s at %s) is missing from the store; another Mac's copy replaced it. Run it again.\n",
		rec.Action, rec.At.Local().Format(time.DateTime))
}

//gavel:serial switches gkit's color state with color.SetEnabled
func TestLostSaveIsReportedUntilThisMacSavesAgain(t *testing.T) {
	h, lost := lostSaveSetup(t)
	out, errs := h.mustFail(1, "st")
	wantLost := fmt.Sprintf("lost: push ~/.bashrc at 2026-09-23 17:55:02 (generation %d); run it again", lost.Generation)
	if !strings.Contains(out, "last save here: "+wantLost+"\n") || !strings.Contains(out, "drift: none\n") {
		t.Fatalf("st after a lost save: %q", out)
	}
	if errs != "" {
		t.Fatalf("st also warned on stderr: %q", errs)
	}
	restore := color.SetEnabled(true)
	_, out, _ = h.run("st")
	red := color.Red5(wantLost)
	restore()
	if !strings.Contains(out, "last save here: "+red+"\n") {
		t.Fatalf("lost save not red: %q", out)
	}

	code, out, errs := h.run("ls")
	if code != 0 || errs != lostWarning(lost) || !strings.Contains(out, "~/.bashrc") {
		t.Fatalf("ls after a lost save: code %d stdout %q stderr %q", code, out, errs)
	}
	if _, _, errs := h.run("diff"); errs != lostWarning(lost) {
		t.Fatalf("diff after a lost save: stderr %q", errs)
	}

	h.write(".profile", "p2\n", 0o644)
	code, _, errs = h.run("push", "~/.profile")
	if code != 0 || errs != lostWarning(lost) {
		t.Fatalf("push of another entry: code %d stderr %q", code, errs)
	}
	next := h.lastSave()
	if next.Action != "push ~/.profile" || next.ID == lost.ID {
		t.Fatalf("record after the next save: %+v", next)
	}
	if _, errs := h.mustFail(0, "ls"); errs != "" {
		t.Fatalf("warning outlived the next save: %q", errs)
	}
	if out := h.mustRun("st"); !strings.Contains(out, fmt.Sprintf("last save here: in store (generation %d, 2026-09-23 17:55:02)\n", next.Generation)) {
		t.Fatalf("st after the next save: %q", out)
	}
}

func TestRerunningTheLostCommandClearsIt(t *testing.T) {
	t.Parallel()
	h, lost := lostSaveSetup(t)
	if _, errs := h.mustFail(0, "push", "~/.bashrc"); errs != lostWarning(lost) {
		t.Fatalf("re-run push: stderr %q", errs)
	}
	again := h.lastSave()
	if again.Action != "push ~/.bashrc" || again.ID == lost.ID || again.Generation != h.generation() {
		t.Fatalf("record after re-running: %+v", again)
	}
	if out := h.mustRun("st"); !strings.Contains(out, fmt.Sprintf("last save here: in store (generation %d, ", again.Generation)) {
		t.Fatalf("st after re-running: %q", out)
	}
}

func TestLastSaveStaysInStoreUnderAnotherMacsLaterSave(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	h.mustRun("add", h.write(".bashrc", "one\n", 0o644))
	mine := h.lastSave()
	current, err := os.ReadFile(h.store)
	if err != nil {
		t.Fatal(err)
	}
	h.replaceWithOtherMacSave(current, func(*lockbox.Store) {})
	if h.generation() != mine.Generation+1 {
		t.Fatalf("fixture: generation %d", h.generation())
	}
	out, errs := h.mustFail(0, "st")
	if !strings.Contains(out, fmt.Sprintf("last save here: in store (generation %d, 2026-09-23 17:55:02)\n", mine.Generation)) || errs != "" {
		t.Fatalf("st under a later save: stdout %q stderr %q", out, errs)
	}
}

func TestLastSaveNoneAndUnknown(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	rec := h.lastSave()
	keyID := h.keyID()
	if err := os.Remove(h.app.lastSaveFile(keyID)); err != nil {
		t.Fatal(err)
	}
	if out := h.mustRun("st"); !strings.Contains(out, "last save here: none\n") {
		t.Fatalf("st without a record: %q", out)
	}

	stale := rec
	stale.ID = strings.Repeat("0", 32)
	stale.Generation = 0
	if err := lockbox.RecordLastSave(h.app.lastSaveFile(keyID), lockbox.SaveRecord{ID: stale.ID, Generation: stale.Generation, At: stale.At, Action: stale.Action}); err != nil {
		t.Fatal(err)
	}
	if out := h.mustRun("st"); !strings.Contains(out, "last save here: unknown (older than the save log)\n") {
		t.Fatalf("st with a record older than the log: %q", out)
	}

	// Another build rewrote the store with the same key and no save log.
	file, err := os.ReadFile(h.store)
	if err != nil {
		t.Fatal(err)
	}
	hdr, err := lockbox.ParseHeader(file)
	if err != nil {
		t.Fatal(err)
	}
	st, err := lockbox.Create(h.store, hdr, h.keys.Keys[keyID])
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}
	st.Close()
	stale.Generation = hdr.Generation
	if err := lockbox.RecordLastSave(h.app.lastSaveFile(keyID), lockbox.SaveRecord{ID: stale.ID, Generation: stale.Generation, At: stale.At, Action: stale.Action}); err != nil {
		t.Fatal(err)
	}
	if out := h.mustRun("st"); !strings.Contains(out, "last save here: unknown (older than the save log)\n") {
		t.Fatalf("st with an empty save log: %q", out)
	}
	if _, errs := h.mustFail(0, "ls"); errs != "" {
		t.Fatalf("ls warned without a lost save: %q", errs)
	}
}

func TestUnwritableRecordOnlyWarns(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	blocker := filepath.Join(h.root, "state-is-a-file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.app.env.StateHome = blocker
	gen := h.generation()
	code, _, errs := h.run("add", h.write(".bashrc", "x\n", 0o644))
	if code != 0 || !strings.Contains(errs, "macfit: warning: could not record this Mac's last save: ") {
		t.Fatalf("add with an unwritable record: code %d stderr %q", code, errs)
	}
	if h.generation() != gen+1 {
		t.Fatalf("store not saved: generation %d, want %d", h.generation(), gen+1)
	}
}
