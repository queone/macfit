package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/queone/gkit/lockbox"
)

// saves lists the harness store's saves, newest first.
func (h *harness) saves() []lockbox.SaveRecord {
	h.t.Helper()
	st := h.openStore()
	defer st.Close()
	saves, err := st.Saves()
	if err != nil {
		h.t.Fatal(err)
	}
	return saves
}

// newestSave is the id of the harness store's newest save.
func (h *harness) newestSave() string {
	h.t.Helper()
	return h.saves()[0].ID
}

// storeKey is the data key of the harness store.
func (h *harness) storeKey() []byte {
	h.t.Helper()
	return h.keys.Keys[h.keyID()]
}

// trackedFile starts a store and adds ~/.bashrc with content.
func trackedFile(t *testing.T, content string) (*harness, string) {
	t.Helper()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", content, 0o644)
	h.mustRun("add", live)
	return h, live
}

// refuses runs args, wants exit code want and a stderr holding msg, and
// checks that the store was not saved.
func (h *harness) refuses(want int, msg string, args ...string) {
	h.t.Helper()
	gen := h.generation()
	_, errs := h.mustFail(want, args...)
	if !strings.Contains(errs, msg) {
		h.t.Fatalf("%v: stderr %q lacks %q", args, errs, msg)
	}
	if h.generation() != gen {
		h.t.Fatalf("%v saved the store", args)
	}
}

func TestMessageFlagRecordsWhyInTheLog(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "one\n", 0o644)
	h.mustRun("add", live, "-m", "start tracking")
	first, _, _ := strings.Cut(h.mustRun("log"), "\n")
	want := shortID(h.newestSave()) + "  " + testNow.Format("2006-01-02 15:04:05") + "  a  tester  add ~/.bashrc  \"start tracking\""
	if first != want {
		t.Fatalf("log line %q, want %q", first, want)
	}
	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push")
	if first, _, _ := strings.Cut(h.mustRun("log"), "\n"); !strings.HasSuffix(first, "  tester  push ~/.bashrc") {
		t.Fatalf("push without -m: %q", first)
	}
}

func TestLogListsSavesNewestFirstAndFiltersByTarget(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	h.mustRun("add", h.write(".zshrc", "z\n", 0o644))
	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push", live)
	lines := strings.Split(strings.TrimSpace(h.mustRun("log")), "\n")
	for i, want := range []string{"push ~/.bashrc", "add ~/.zshrc", "add ~/.bashrc", "init"} {
		if i >= len(lines) || !strings.HasSuffix(lines[i], "tester  "+want) {
			t.Fatalf("log line %d: %q, want %s", i, lines, want)
		}
	}
	got := strings.Split(strings.TrimSpace(h.mustRun("log", "~/.bashrc")), "\n")
	if len(got) != 2 || !strings.HasSuffix(got[0], "push ~/.bashrc") || !strings.HasSuffix(got[1], "add ~/.bashrc") {
		t.Fatalf("log TARGET: %q", got)
	}
}

func TestShowNamesWhatASaveChanged(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	h.mustRun("set", "~/.bashrc", "-M", "600")
	h.write(".bashrc", "two\n", 0o600)
	h.mustRun("push")
	id := h.newestSave()
	out := h.mustRun("show", id[:6])
	want := strings.Split(h.mustRun("log"), "\n")[0] + "\n  ~/.bashrc, host a: content\n"
	if out != want {
		t.Fatalf("show %q, want %q", out, want)
	}
	if out := h.mustRun("show", id, "-V"); !strings.Contains(out, "-one") || !strings.Contains(out, "+two") {
		t.Fatalf("show -V: %q", out)
	}
	added := h.saves()[2].ID
	if out := h.mustRun("show", added); !strings.Contains(out, "  ~/.bashrc, host a: added\n") {
		t.Fatalf("show add: %q", out)
	}
	if out := h.mustRun("show", h.saves()[1].ID); !strings.Contains(out, "  ~/.bashrc, host a: mode\n") {
		t.Fatalf("show set: %q", out)
	}
	h.mustRun("set", "~/.bashrc", "-M", "600")
	if out := h.mustRun("show", h.newestSave()); !strings.Contains(out, "  ~/.bashrc, host a: unchanged\n") {
		t.Fatalf("show of a save that changed nothing: %q", out)
	}
	st := h.openStore()
	defer st.Close()
	if what, err := changeOf(st, lockbox.EntryState{}, nil, true); err != nil || !slices.Equal(what, []string{"recorded"}) {
		t.Fatalf("first save after the schema move: %v %v", what, err)
	}
}

func TestRestoreChangesOnlyTheStore(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	first := h.newestSave()
	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push")
	out := h.mustRun("restore", first[:8], live, "-m", "undo")
	if !strings.Contains(out, "~/.bashrc, host a (in the store, as of save "+first[:8]+")") || !strings.Contains(out, "macfit pull -f") {
		t.Fatalf("restore output: %q", out)
	}
	if got := h.read(".bashrc"); got != "two\n" {
		t.Fatalf("restore touched the live file: %q", got)
	}
	if got := h.mustRun("cat", "~/.bashrc"); got != "one\n" {
		t.Fatalf("store content after restore: %q", got)
	}
	if out, _ := h.mustFail(1, "diff"); out != "M ~/.bashrc\n" {
		t.Fatalf("diff after restore: %q", out)
	}
	if out := h.mustRun("pull"); out != line("would overwrite", "~/.bashrc") {
		t.Fatalf("pull plan after restore: %q", out)
	}
	if r := h.saves()[0]; r.Action != "restore "+first[:8]+" ~/.bashrc" || r.Message != "undo" {
		t.Fatalf("restore save: %+v", r)
	}
}

func TestRestoreBringsBackARemovedEntry(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	first := h.newestSave()
	h.mustRun("rm", live)
	if out := h.mustRun("ls"); strings.Contains(out, "~/.bashrc") {
		t.Fatalf("ls after rm: %q", out)
	}
	h.mustRun("restore", first, "~/.bashrc")
	if out := h.mustRun("ls"); !strings.Contains(out, "~/.bashrc") {
		t.Fatalf("ls after restore: %q", out)
	}
	if got := h.mustRun("cat", "~/.bashrc"); got != "one\n" {
		t.Fatalf("restored content: %q", got)
	}
}

func TestRestoreRefusesAndSavesNothing(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	first := h.newestSave()
	h.refuses(1, "no save ffffffff in the store; run `macfit log`", "restore", "ffffffff", live)
	h.refuses(2, "usage", "restore", first)
	h.refuses(1, "too short", "restore", first[:3], live)

	h.mustRun("add", h.write(".zshrc", "z\n", 0o644))
	h.refuses(1, "~/.zshrc did not exist at save "+first[:8]+"; pick a later save", "restore", first, "~/.zshrc")

	// Rebind the entry to every Mac, then add this Mac's own: restoring the
	// global entry to its old binding would collide with the new one.
	h.mustRun("set", "~/.bashrc", "-g")
	h.mustRun("add", live)
	h.refuses(1, "another live entry holds ~/.bashrc; run `macfit rm ~/.bashrc` first", "restore", first, "~/.bashrc", "-H", "")

	// Purged content cannot return.
	h2, live2 := trackedFile(t, "secret\n")
	before := h2.newestSave()
	h2.mustRun("rm", live2)
	h2.app.readLine = func(string) (string, error) { return "y", nil }
	h2.mustRun("purge", "~/.bashrc")
	h2.refuses(1, "~/.bashrc's content at save "+before[:8]+" was purged and cannot return", "restore", before, "~/.bashrc")

	// A prefix that names two saves: add saves until two ids share 4 characters.
	st := h.openStore()
	seen := map[string]bool{}
	shared := ""
	for i := 0; i < 5000 && shared == ""; i++ {
		r, err := st.SaveLogged(lockbox.SaveInfo{Host: "a", Action: "filler", At: testNow})
		if err != nil {
			t.Fatal(err)
		}
		if seen[r.ID[:4]] {
			shared = r.ID[:4]
		}
		seen[r.ID[:4]] = true
	}
	st.Close()
	if shared == "" {
		t.Fatal("no two save ids shared a prefix")
	}
	h.refuses(1, "save prefix "+shared+" names 2 saves", "restore", shared, live)

	// Saves before the recorded history and entries without content cannot
	// be made through macfit, so check their hints directly.
	for _, tc := range []struct {
		err  error
		want string
	}{
		{lockbox.ErrNoHistory, "save abcd1234 is older than the recorded history; pick a later save from `macfit log`"},
		{lockbox.ErrNoContent, "~/.bashrc held no content at save abcd1234; pick another save from `macfit log ~/.bashrc`"},
	} {
		if got := restoreHint("~/.bashrc", "abcd1234", tc.err); got != tc.want {
			t.Fatalf("hint for %v: %q", tc.err, got)
		}
	}
}

func TestPurgeErasesARemovedEntryAfterAPrompt(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "secret\n")
	h.write(".bashrc", "still secret\n", 0o644)
	h.mustRun("push")
	pushed := h.newestSave()
	h.mustRun("rm", live)

	h.app.readLine = func(string) (string, error) { return "n", nil }
	h.refuses(1, "nothing purged", "purge", "~/.bashrc")

	var prompt string
	h.app.readLine = func(p string) (string, error) { prompt = p; return "y", nil }
	out := h.mustRun("purge", "~/.bashrc", "-m", "leaked token")
	if out != line("purged", "~/.bashrc (host a, 2 versions)") {
		t.Fatalf("purge output: %q", out)
	}
	for _, want := range []string{"all 2 stored versions of ~/.bashrc", "Conflict copies, backups, APFS local snapshots, and iCloud file versions", "The path and save messages stay", "[y/N]"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt lacks %q: %q", want, prompt)
		}
	}
	st := h.openStore()
	all, err := st.AllEntries()
	if err != nil {
		t.Fatal(err)
	}
	versions, err := st.Versions(all[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()
	for _, v := range versions {
		if !v.Purged || len(v.Content) != 0 {
			t.Fatalf("version not purged: %+v", v)
		}
	}
	if r := h.saves()[0]; r.Action != "purge ~/.bashrc" || r.Message != "leaked token" {
		t.Fatalf("purge save: %+v", r)
	}
	if out := h.mustRun("show", h.newestSave()); !strings.Contains(out, "  ~/.bashrc, host a: purged\n") {
		t.Fatalf("show purge: %q", out)
	}
	if out := h.mustRun("show", pushed, "-V"); !strings.Contains(out, "(content purged; no diff)") || strings.Contains(out, "secret") {
		t.Fatalf("show -V of purged content: %q", out)
	}
	if raw, err := os.ReadFile(h.store); err != nil || strings.Contains(string(raw), "secret") {
		t.Fatalf("store file: %v", err)
	}
}

func TestPurgeRefusals(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	h.refuses(1, "~/.bashrc, host a is live; run `macfit rm ~/.bashrc` first", "purge", live)
	h.mustRun("rm", live)
	h.refuses(2, "usage", "purge", "~/.bashrc", "-f")
	h.app.isTerminal = func() bool { return false }
	h.refuses(1, "purge needs a terminal to confirm; it has no flag to skip the prompt", "purge", "~/.bashrc")
	h.refuses(1, "~/.zshrc has no removed entry", "purge", "~/.zshrc")
}

func TestRestoreAndPurgeGoThroughApprove(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	first := h.newestSave()
	h.mustRun("rm", live)
	var asked []string
	h.app.approve = func(req approval) error {
		asked = append(asked, req.action+" "+strings.Join(req.targets, " "))
		return errors.New("not approved")
	}
	h.refuses(1, "not approved; nothing restored", "restore", first, "~/.bashrc")
	h.refuses(1, "not approved", "purge", "~/.bashrc")
	if !slices.Equal(asked, []string{"restore ~/.bashrc", "purge ~/.bashrc"}) {
		t.Fatalf("approve calls: %q", asked)
	}
}

func TestConflictCopyWarningDescribesTheSplit(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	shared := h.newestSave()
	dir := filepath.Dir(h.store)
	base, err := os.ReadFile(h.store)
	if err != nil {
		t.Fatal(err)
	}
	// One copy splits off and saves on Mac b; the store then saves here.
	split := filepath.Join(dir, "macfit 2.store")
	if err := os.WriteFile(split, base, 0o600); err != nil {
		t.Fatal(err)
	}
	other, err := lockbox.Load(split, h.storeKey())
	if err != nil {
		t.Fatal(err)
	}
	copySave, err := other.SaveLogged(lockbox.SaveInfo{Host: "b", Action: "push ~/.zshrc", At: testNow})
	if err != nil {
		t.Fatal(err)
	}
	other.Close()
	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push")
	storeSave := h.newestSave()

	_, _, errs := h.run("ls")
	want := "warning: sync conflict copy " + split + " split from the store after save " + shortID(shared) + " (" +
		testNow.Format("2006-01-02 15:04:05") + "); the store holds 1 saves the copy lacks; the copy holds 1 saves the store lacks; run macfit merge '" + split + "'"
	if !strings.Contains(errs, want) {
		t.Fatalf("warning %q lacks %q", errs, want)
	}
	_, out, _ := h.run("st")
	for _, w := range []string{"    store  " + shortID(storeSave) + "  a  push ~/.bashrc\n", "    copy   " + shortID(copySave.ID) + "  b  push ~/.zshrc\n"} {
		if !strings.Contains(out, w) {
			t.Fatalf("st lacks %q: %q", w, out)
		}
	}
	os.Remove(split)

	// A copy that saved nothing of its own.
	stale := filepath.Join(dir, "macfit 3.store")
	if err := os.WriteFile(stale, base, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, errs := h.run("ls"); !strings.Contains(errs, "warning: sync conflict copy "+stale+" holds nothing the store lacks; move it aside") {
		t.Fatalf("stale copy: %q", errs)
	}
	os.Remove(stale)

	// A copy with the same key but none of the store's saves.
	hdr, err := lockbox.ParseHeader(base)
	if err != nil {
		t.Fatal(err)
	}
	hdr.Generation = 0
	unrelated := filepath.Join(dir, "macfit (1).store")
	st, err := lockbox.Create(unrelated, hdr, h.storeKey())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveLogged(lockbox.SaveInfo{Host: "b", Action: "init", At: testNow}); err != nil {
		t.Fatal(err)
	}
	st.Close()
	_, _, errs = h.run("ls")
	if !strings.Contains(errs, "warning: sync conflict copy "+unrelated+" shares no save with the store") {
		t.Fatalf("unrelated copy: %q", errs)
	}
	_, out, _ = h.run("st")
	if strings.Contains(errs+out, "merge") {
		t.Fatalf("an unrelated copy cannot merge, yet output names merge: %q %q", errs, out)
	}
}

func TestSetRefusesAnOldModeFlag(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	h.refuses(2, "-m is the save message now; to set the mode, use -M 600", "set", "~/.bashrc", "-H", "b", "-m", "600")
	h.mustRun("set", "~/.bashrc", "-M", "600", "-m", "tighten")
	if r := h.saves()[0]; r.Action != "set ~/.bashrc -M 0600" || r.Message != "tighten" {
		t.Fatalf("set save: %+v", r)
	}
}

func TestEverySavingCommandTakesAMessage(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N", "-m", "new store")
	live := h.write(".bashrc", "one\n", 0o644)
	h.mustRun("add", live)
	h.mustRun("rm", live, "-m", "not needed")
	h.mustRun("key", "passphrase", "--message", "rotate")
	got := map[string]string{}
	for _, r := range h.saves() {
		got[strings.Fields(r.Action)[0]] = r.Message
	}
	for action, want := range map[string]string{"init": "new store", "add": "", "rm": "not needed", "key": "rotate"} {
		if got[action] != want {
			t.Fatalf("%s message %q, want %q (all: %v)", action, got[action], want, got)
		}
	}
}

// noHistoryStore puts a store with no save log at the harness path, as a
// build before the history wrote it.
func noHistoryStore(t *testing.T, h *harness) {
	t.Helper()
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
	// A store written with no save log, as a build before the history wrote it.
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
}

func TestFirstChangeOnAStoreWithoutHistoryWritesABaseline(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	noHistoryStore(t, h)
	h.mustRun("add", h.write(".bashrc", "one\n", 0o644))
	var actions []string
	for _, r := range h.saves() {
		actions = append(actions, r.Action)
	}
	if !slices.Equal(actions, []string{"add ~/.bashrc", "history start"}) {
		t.Fatalf("saves after the first add: %q", actions)
	}
	h.mustRun("add", h.write(".zshrc", "z\n", 0o644))
	if n := len(h.saves()); n != 3 {
		t.Fatalf("second add wrote %d saves in all, want 3", n)
	}
}

func TestRefusedCommandsOnAStoreWithoutHistoryWriteNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	noHistoryStore(t, h)
	if err := os.MkdirAll(filepath.Join(h.home, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	h.refuses(1, "is not a regular file", "add", filepath.Join(h.home, "adir"))
	h.refuses(1, "is not registered", "rm", "~/.bashrc")
	h.refuses(1, "is not registered", "set", "~/.bashrc", "-M", "600")
	h.refuses(1, "no save abcd in the store", "restore", "abcd", "~/.bashrc")
	h.refuses(1, "has no removed entry", "purge", "~/.bashrc")
	if code, _, _ := h.run("push"); code != 0 {
		t.Fatalf("push with nothing to send: exit %d", code)
	}
	if n := len(h.saves()); n != 0 {
		t.Fatalf("refused commands wrote %d saves", n)
	}
}

func TestPurgeOfOneVersionUsesTheSingular(t *testing.T) {
	t.Parallel()
	h, live := trackedFile(t, "one\n")
	h.mustRun("rm", live)
	var prompt string
	h.app.readLine = func(p string) (string, error) { prompt = p; return "y", nil }
	if out := h.mustRun("purge", "~/.bashrc"); out != line("purged", "~/.bashrc (host a, 1 version)") {
		t.Fatalf("purge output: %q", out)
	}
	if !strings.HasPrefix(prompt, "Purge erases the only stored version of ~/.bashrc (host a) for good.\n") {
		t.Fatalf("prompt: %q", prompt)
	}
}
