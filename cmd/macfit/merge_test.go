package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/queone/gkit/lockbox"
)

// splitCopy copies the harness store to a sync conflict copy named name
// beside it, then applies change to the copy as Mac b would, in one save.
func (h *harness) splitCopy(name string, change func(*lockbox.Store)) string {
	h.t.Helper()
	p := filepath.Join(filepath.Dir(h.store), name)
	b, err := os.ReadFile(h.store)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		h.t.Fatal(err)
	}
	st, err := lockbox.Load(p, h.storeKey())
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close()
	change(st)
	if _, err := st.SaveLogged(lockbox.SaveInfo{Host: "b", User: "other", Action: "change on b", At: testNow}); err != nil {
		h.t.Fatal(err)
	}
	return p
}

// must fails the test on err.
func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// addOnCopy adds target to a copy with content, bound to host.
func addOnCopy(t *testing.T, st *lockbox.Store, target, host, content string) {
	t.Helper()
	e, err := st.AddEntry(target, 0o644, host, lockbox.UnknownOwnership)
	must(t, err)
	_, err = st.AddVersion(e.ID, []byte(content), "b")
	must(t, err)
}

// bothChanged builds a store and a copy that both changed ~/.bashrc.
func bothChanged(t *testing.T) (*harness, string) {
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) {
		_, err := st.AddVersion(entryNamed(t, st, "~/.bashrc").ID, []byte("other\n"), "b")
		must(t, err)
	})
	h.write(".bashrc", "this\n", 0o644)
	h.mustRun("push")
	return h, cp
}

func TestMergeTakesInACopysSaves(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.zshrc", "a", "z\n") })
	before, err := os.ReadFile(cp)
	must(t, err)
	h.app.readLine = mustNotPrompt(t)
	out := h.mustRun("merge", cp, "-m", "take in b")
	if !strings.Contains(out, line("merged", "~/.zshrc, host a")) || !strings.Contains(out, "move it aside, then run `macfit pull`") {
		t.Fatalf("merge output: %q", out)
	}
	if r := h.saves()[0]; r.Action != "merge "+cp || r.Message != "take in b" {
		t.Fatalf("merge save: %+v", r)
	}
	if after, err := os.ReadFile(cp); err != nil || !bytes.Equal(before, after) {
		t.Fatalf("merge changed the copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(h.home, ".zshrc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("merge wrote a live file: %v", err)
	}
	if out := h.mustRun("pull"); !strings.Contains(out, line("would write", "~/.zshrc")) {
		t.Fatalf("pull plan after merge: %q", out)
	}
}

func TestMergeStopsOnAnEntryBothCopiesChanged(t *testing.T) {
	t.Parallel()
	h, cp := bothChanged(t)
	h.refuses(1, "merge: conflict ~/.bashrc@a: both copies changed this entry: this ~/.bashrc@a, other ~/.bashrc@a", "merge", cp)
	_, errs := h.mustFail(1, "merge", cp)
	if !strings.Contains(errs, "nothing saved; pick a side for each conflict with -k") {
		t.Fatalf("conflict hint: %q", errs)
	}
	h.mustRun("merge", cp, "-k", "~/.bashrc@a=other")
	if got := h.mustRun("cat", "~/.bashrc"); got != "other\n" {
		t.Fatalf("other side: %q", got)
	}

	h, cp = bothChanged(t)
	gen := h.generation()
	h.mustRun("merge", cp, "--keep=~/.bashrc@a=this")
	if got := h.mustRun("cat", "~/.bashrc"); got != "this\n" {
		t.Fatalf("this side: %q", got)
	}
	if h.generation() != gen+1 {
		t.Fatalf("merge wrote %d saves, want 1", h.generation()-gen)
	}
}

func TestMergeStopsOnATargetBothCopiesAdded(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		host, flag, key string
	}{{"a", "", "~/.zshrc@a"}, {"", "-g", "~/.zshrc@global"}} {
		h, _ := trackedFile(t, "one\n")
		cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.zshrc", tc.host, "theirs\n") })
		args := []string{"add", h.write(".zshrc", "ours\n", 0o644)}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		h.mustRun(args...)
		h.refuses(1, "merge: conflict "+tc.key+": this copy and the other copy both hold "+tc.key, "merge", cp)
		h.mustRun("merge", cp, "-k", tc.key+"=other")
		if got := h.mustRun("cat", "~/.zshrc", "-H", tc.host); got != "theirs\n" {
			t.Fatalf("%s: other side: %q", tc.key, got)
		}
	}
}

func TestMergeKeyEscapesPercentAndAt(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ target, host, want string }{
		{"~/.n", "a", "~/.n@a"},
		{"~/.n", "", "~/.n@global"},
		{"~/.n@", "a", "~/.n%40@a"},
		{"~/.n", "@a", "~/.n@%40a"},
		{"~/.n%40", "a", "~/.n%2540@a"},
		{"~/a@b", "c", "~/a%40b@c"},
		{"~/a", "b@c", "~/a@b%40c"},
	} {
		if got := mergeKey(tc.target, tc.host); got != tc.want {
			t.Errorf("mergeKey(%q, %q) = %q, want %q", tc.target, tc.host, got, tc.want)
		}
	}
}

func TestMergeStopsOnATargetWithPercentAndAt(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.n@x%", "a", "theirs\n") })
	h.mustRun("add", h.write(".n@x%", "ours\n", 0o644))
	const key = "~/.n%40x%25@a"
	h.refuses(1, "merge: conflict "+key+": this copy and the other copy both hold "+key, "merge", cp)
	h.mustRun("merge", cp, "-k", key+"=other")
	if got := h.mustRun("cat", "~/.n@x%"); got != "theirs\n" {
		t.Fatalf("other side: %q", got)
	}
}

func TestMergeKeysARebindByTheSharedSave(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) {
		must(t, st.SetHost(entryNamed(t, st, "~/.bashrc").ID, "b"))
	})
	h.write(".bashrc", "this\n", 0o644)
	h.mustRun("push")
	h.refuses(1, "merge: conflict ~/.bashrc@a: both copies changed this entry: this ~/.bashrc@a, other ~/.bashrc@b", "merge", cp)
	h.mustRun("merge", cp, "-k", "~/.bashrc@a=other")
	if out := h.mustRun("ls"); !strings.Contains(out, "\nb ") {
		t.Fatalf("other side's binding: %q", out)
	}
}

func TestMergeKeepsAPurgeFromTheCopy(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "secret\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) {
		id := entryNamed(t, st, "~/.bashrc").ID
		must(t, st.RemoveEntry(id))
		must(t, st.Purge(id))
	})
	h.write(".bashrc", "still secret\n", 0o644)
	h.mustRun("push")
	h.mustRun("merge", cp)
	st := h.openStore()
	defer st.Close()
	all, err := st.AllEntries()
	must(t, err)
	versions, err := st.Versions(all[0].ID)
	must(t, err)
	for _, v := range versions {
		if !v.Purged || len(v.Content) != 0 {
			t.Fatalf("merge brought purged content back: %+v", v)
		}
	}
}

func TestMergeRefusesAndSavesNothing(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	dir := filepath.Dir(h.store)
	h.refuses(1, "is the store itself", "merge", h.store)
	junk := filepath.Join(dir, "macfit 3.store")
	must(t, os.WriteFile(junk, []byte("x"), 0o600))
	h.refuses(1, "nothing saved", "merge", junk)
	os.Remove(junk)

	hdr, err := lockbox.ParseHeader(mustRead(t, h.store))
	must(t, err)
	hdr.Generation = 0
	unrelated := filepath.Join(dir, "macfit (1).store")
	st, err := lockbox.Create(unrelated, hdr, h.storeKey())
	must(t, err)
	_, err = st.SaveLogged(lockbox.SaveInfo{Host: "b", Action: "init", At: testNow})
	must(t, err)
	st.Close()
	h.refuses(1, "shares no save with the store, so it cannot merge; nothing saved", "merge", unrelated)
	os.Remove(unrelated)

	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.zshrc", "a", "z\n") })
	h.refuses(1, "-k nope@a names no conflict; nothing saved", "merge", cp, "-k", "nope@a=this")
	h.refuses(2, `picks "mine"; the side is this or other`, "merge", cp, "-k", "~/.zshrc@a=mine")
	h.refuses(2, "is not KEY=this or KEY=other", "merge", cp, "-k", "this")
	h.mustRun("merge", cp)

	// The copy gets another save after the merge took it in.
	again, err := lockbox.Load(cp, h.storeKey())
	must(t, err)
	_, err = again.SaveLogged(lockbox.SaveInfo{Host: "b", Action: "later on b", At: testNow})
	must(t, err)
	again.Close()
	h.refuses(1, "was merged before and has saves since; move it aside", "merge", cp)
}

// mustRead reads a file or fails the test.
func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	must(t, err)
	return b
}

func TestMergeOfACopyWithNothingNewSavesNothing(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := filepath.Join(filepath.Dir(h.store), "macfit 2.store")
	must(t, os.WriteFile(cp, mustRead(t, h.store), 0o600))
	gen := h.generation()
	if out := h.mustRun("merge", cp); out != cp+" holds nothing the store lacks; nothing to merge, so move it aside\n" {
		t.Fatalf("merge output: %q", out)
	}
	if h.generation() != gen {
		t.Fatal("merge saved the store")
	}
}

func TestMergeGoesThroughApprove(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.zshrc", "a", "z\n") })
	var asked []string
	h.app.approve = func(req approval) error {
		asked = append(asked, req.action+" "+strings.Join(req.targets, " "))
		return errors.New("not approved")
	}
	h.refuses(1, "not approved; nothing saved", "merge", cp)
	if len(asked) != 1 || asked[0] != "merge "+cp {
		t.Fatalf("approve calls: %q", asked)
	}
}

func TestSplitWarningAfterMerge(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.zshrc", "a", "z\n") })
	if _, _, errs := h.run("ls"); !strings.Contains(errs, "; run macfit merge '"+cp+"'") {
		t.Fatalf("warning before merge: %q", errs)
	}
	h.mustRun("merge", cp)
	_, _, errs := h.run("ls")
	if errs != "macfit: warning: sync conflict copy "+cp+" holds nothing the store lacks; move it aside\n" {
		t.Fatalf("warning after merge: %q", errs)
	}
	_, out, _ := h.run("st")
	if !strings.Contains(out, "last save here: in store") || strings.Contains(out, "split") || strings.Contains(out, "run macfit merge") {
		t.Fatalf("st after merge: %q", out)
	}
}

func TestMergeBringsAnotherMacsLostSaveBack(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	base := mustRead(t, h.store)

	// Mac b saves, then iCloud keeps Mac a's copy and sets Mac b's aside.
	macB := *h.app
	macB.host = "b"
	macB.env.StateHome = filepath.Join(h.root, "state-b")
	runB := func(args ...string) (int, string, string) {
		h.out.Reset()
		h.errb.Reset()
		code := macB.run(append([]string{"-s", h.store}, args...))
		return code, h.out.String(), h.errb.String()
	}
	if code, _, errs := runB("add", "-g", h.write(".zshrc", "z\n", 0o644)); code != 0 {
		t.Fatalf("Mac b add: %s", errs)
	}
	cp := filepath.Join(filepath.Dir(h.store), "macfit 2.store")
	must(t, os.WriteFile(cp, mustRead(t, h.store), 0o600))
	must(t, os.WriteFile(h.store, base, 0o600))
	h.write(".bashrc", "two\n", 0o644)
	h.mustRun("push")
	if _, out, _ := runB("st"); !strings.Contains(out, "last save here: lost") {
		t.Fatalf("Mac b before merge: %q", out)
	}

	h.mustRun("merge", cp)
	if _, out, _ := runB("st"); !strings.Contains(out, "last save here: in store") {
		t.Fatalf("Mac b after merge: %q", out)
	}
	if _, _, errs := runB("ls"); strings.Contains(errs, "missing from the store") {
		t.Fatalf("Mac b still warns: %q", errs)
	}
}

func TestMergeKeepsDifferentFilesAddedOnBothCopies(t *testing.T) {
	t.Parallel()
	h, _ := trackedFile(t, "one\n")
	cp := h.splitCopy("macfit 2.store", func(st *lockbox.Store) { addOnCopy(t, st, "~/.vimrc", "a", "v\n") })
	h.mustRun("add", h.write(".zshrc", "z\n", 0o644))
	h.mustRun("merge", cp)
	for target, want := range map[string]string{"~/.zshrc": "z\n", "~/.vimrc": "v\n", "~/.bashrc": "one\n"} {
		if got := h.mustRun("cat", target); got != want {
			t.Fatalf("%s after merge: %q, want %q", target, got, want)
		}
	}
}

// A split before the recorded history cannot be built through macfit, so
// check its hint directly.
func TestMergeHintForASplitBeforeTheHistory(t *testing.T) {
	t.Parallel()
	if got := mergeHint("c.store", lockbox.ErrNoHistory); got != "c.store split before the store recorded its history, so it cannot merge" {
		t.Fatalf("hint: %q", got)
	}
}

func TestMergeIntoAStoreWithNoSavesWritesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	noHistoryStore(t, h)
	cp := filepath.Join(filepath.Dir(h.store), "macfit 2.store")
	must(t, os.WriteFile(cp, mustRead(t, h.store), 0o600))
	other, err := lockbox.Load(cp, h.storeKey())
	must(t, err)
	_, err = other.SaveLogged(lockbox.SaveInfo{Host: "b", Action: "change on b", At: testNow})
	must(t, err)
	other.Close()
	before := mustRead(t, h.store)
	if code, _, errs := h.run("merge", cp); code != 1 || !strings.Contains(errs, "nothing saved") {
		t.Fatalf("merge into a store with no saves: exit %d, %q", code, errs)
	}
	if !bytes.Equal(before, mustRead(t, h.store)) {
		t.Fatal("a refused merge changed the store file")
	}
}

func TestGlobalIsAReservedHostName(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.mustRun("init", "-N")
	live := h.write(".bashrc", "everywhere\n", 0o644)
	h.mustRun("add", live, "-g")
	h.refuses(2, "global is reserved for entries on every Mac; use -g", "add", h.write(".zshrc", "z\n", 0o644), "-H", "global")
	h.refuses(2, "global is reserved for entries on every Mac; use -g", "set", "~/.bashrc", "-H", "global")
	h.write(".bashrc", "this mac\n", 0o644)
	h.mustRun("add", live)
	if got := h.mustRun("cat", "~/.bashrc", "-H", "global"); got != "everywhere\n" {
		t.Fatalf("cat -H global: %q", got)
	}
	if got := h.mustRun("cat", "~/.bashrc"); got != "this mac\n" {
		t.Fatalf("cat without -H: %q", got)
	}
	if out := h.mustRun("rm", "~/.bashrc", "-H", "global"); out != "removed ~/.bashrc\n" {
		t.Fatalf("rm -H global: %q", out)
	}
}
