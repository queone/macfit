package main

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/queone/gkit/color"
	"github.com/queone/gkit/lockbox"
)

// shortIDLen is how many hex characters of a save id macfit shows.
const shortIDLen = 8

// minPrefixLen is the shortest save-id prefix a SAVE argument accepts.
const minPrefixLen = 4

// splitListCap is the most unique saves st lists for each side of a split.
const splitListCap = 10

// shortID shortens a save id for output.
func shortID(id string) string {
	if len(id) > shortIDLen {
		return id[:shortIDLen]
	}
	return id
}

// saveLine renders one save for log and show: short id, local time, Mac,
// user, action, and the quoted message when there is one.
func saveLine(r lockbox.SaveRecord) string {
	user := r.User
	if user == "" {
		user = "-"
	}
	line := fmt.Sprintf("%s  %s  %s  %s  %s", color.Yel5(shortID(r.ID)), r.At.Local().Format(time.DateTime), r.Host, user, r.Action)
	if r.Message != "" {
		line += "  " + fmt.Sprintf("%q", r.Message)
	}
	return line
}

// resolveSave finds the one save whose id starts with arg.
func resolveSave(st *lockbox.Store, arg string) (lockbox.SaveRecord, error) {
	if len(arg) < minPrefixLen {
		return lockbox.SaveRecord{}, fmt.Errorf("save %q is too short; give %d or more characters of an id from `macfit log`", arg, minPrefixLen)
	}
	saves, err := st.Saves()
	if err != nil {
		return lockbox.SaveRecord{}, err
	}
	var found []lockbox.SaveRecord
	for _, r := range saves {
		if strings.HasPrefix(r.ID, arg) {
			found = append(found, r)
		}
	}
	switch len(found) {
	case 0:
		return lockbox.SaveRecord{}, fmt.Errorf("no save %s in the store; run `macfit log` to list saves", arg)
	case 1:
		return found[0], nil
	}
	return lockbox.SaveRecord{}, fmt.Errorf("save prefix %s names %d saves; give more characters of the id", arg, len(found))
}

// pickAny selects the entry an argument names among live and removed
// entries: the live one pickEntry chooses, else the newest matching removed
// one, preferring an entry bound to the host over a global one.
func (a *app) pickAny(all []lockbox.Entry, arg, host string, explicit bool) *lockbox.Entry {
	var live, removed []lockbox.Entry
	for _, e := range all {
		if e.Removed {
			removed = append(removed, e)
		} else {
			live = append(live, e)
		}
	}
	if pick := a.pickEntry(live, arg, host, explicit); pick != nil {
		return pick
	}
	return a.pickRemoved(removed, arg, host, explicit)
}

// pickRemoved selects the newest removed entry an argument names, preferring
// one bound to the host over a global one.
func (a *app) pickRemoved(removed []lockbox.Entry, arg, host string, explicit bool) *lockbox.Entry {
	keys := a.targetKeys(arg)
	want := a.host
	if explicit {
		want = host
	}
	var bound, global *lockbox.Entry
	for i := range removed {
		e := &removed[i]
		if !e.Removed || !slices.Contains(keys, e.Target) {
			continue
		}
		switch {
		case e.Host == want && (bound == nil || e.ID > bound.ID):
			bound = e
		case !explicit && e.Host == "" && (global == nil || e.ID > global.ID):
			global = e
		}
	}
	if bound != nil {
		return bound
	}
	return global
}

func (a *app) cmdLog(ref storeRef, args []string) int {
	flags, pos, err := parseArgs(args, []flagSpec{{"-H", "--host", true}})
	if err != nil {
		a.errorf("log: usage: macfit log [TARGET...] [-H HOST]")
		return 2
	}
	st, err := a.openStore(ref.path)
	if err != nil {
		a.errorf("log: %s", err)
		return 1
	}
	defer st.Close()
	saves, err := st.Saves()
	if err != nil {
		a.errorf("log: %s", err)
		return 1
	}
	if len(pos) > 0 {
		all, err := st.AllEntries()
		if err != nil {
			a.errorf("log: %s", err)
			return 1
		}
		host, explicit := selectHost(flags)
		touched := map[string]bool{}
		for _, arg := range pos {
			pick := a.pickAny(all, arg, host, explicit)
			if pick == nil {
				a.errorf("log: %s is not registered%s", arg, forHost(host))
				return 1
			}
			states, err := st.EntryHistory(pick.ID)
			if err != nil {
				a.errorf("log: %s", err)
				return 1
			}
			for _, s := range states {
				touched[s.SaveID] = true
			}
		}
		saves = slices.DeleteFunc(saves, func(r lockbox.SaveRecord) bool { return !touched[r.ID] })
	}
	for _, r := range saves {
		fmt.Fprintln(a.stdout, saveLine(r))
	}
	return 0
}

// historyStart reports whether r is the first save that recorded every
// entry's state, so an entry with no earlier state was recorded, not added.
func historyStart(st *lockbox.Store, r lockbox.SaveRecord) bool {
	if r.Parent == "" {
		return true
	}
	_, err := st.EntriesAt(r.Parent)
	return errors.Is(err, lockbox.ErrNoHistory)
}

// versionByID finds one version of an entry.
func versionByID(st *lockbox.Store, entryID, versionID int64) (lockbox.Version, bool, error) {
	versions, err := st.Versions(entryID)
	if err != nil {
		return lockbox.Version{}, false, err
	}
	for _, v := range versions {
		if v.ID == versionID {
			return v, true, nil
		}
	}
	return lockbox.Version{}, false, nil
}

// changeOf names what a save changed in one entry, given its state at the
// save and its state before it, if any.
func changeOf(st *lockbox.Store, now lockbox.EntryState, prev *lockbox.EntryState, start bool) ([]string, error) {
	if prev == nil {
		if start {
			return []string{"recorded"}, nil
		}
		return []string{"added"}, nil
	}
	var what []string
	switch {
	case prev.Removed && !now.Removed:
		what = append(what, "restored")
	case !prev.Removed && now.Removed:
		what = append(what, "removed")
	}
	if now.Target != prev.Target {
		what = append(what, "target")
	}
	if now.Host != prev.Host {
		what = append(what, "host")
	}
	if now.Mode != prev.Mode {
		what = append(what, "mode")
	}
	if now.Ownership != prev.Ownership {
		what = append(what, "owner")
	}
	if now.VersionID != prev.VersionID {
		what = append(what, "content")
	}
	if len(what) == 0 && now.VersionID != 0 {
		// A purge erases content without a new version, so the state repeats.
		v, ok, err := versionByID(st, now.ID, now.VersionID)
		if err != nil {
			return nil, err
		}
		if ok && v.Purged {
			what = append(what, "purged")
		}
	}
	if len(what) == 0 {
		// The command saved the entry without changing it, such as set to the same mode.
		what = append(what, "unchanged")
	}
	return what, nil
}

func (a *app) cmdShow(ref storeRef, args []string) int {
	flags, pos, err := parseArgs(args, []flagSpec{{"-V", "--verbose", false}})
	if err != nil || len(pos) != 1 {
		a.errorf("show: usage: macfit show SAVE [-V]")
		return 2
	}
	verbose := flags["--verbose"] == "true"
	st, err := a.openStore(ref.path)
	if err != nil {
		a.errorf("show: %s", err)
		return 1
	}
	defer st.Close()
	r, err := resolveSave(st, pos[0])
	if err != nil {
		a.errorf("show: %s", err)
		return 1
	}
	states, err := st.SaveEntries(r.ID)
	if err != nil {
		a.errorf("show: %s", err)
		return 1
	}
	fmt.Fprintln(a.stdout, saveLine(r))
	start := historyStart(st, r)
	for _, now := range states {
		history, err := st.EntryHistory(now.ID)
		if err != nil {
			a.errorf("show: %s", err)
			return 1
		}
		var prev *lockbox.EntryState
		for i := range history {
			if history[i].Generation < now.Generation {
				prev = &history[i]
			}
		}
		what, err := changeOf(st, now, prev, start)
		if err != nil {
			a.errorf("show: %s", err)
			return 1
		}
		fmt.Fprintf(a.stdout, "  %s%s: %s\n", now.Target, forHost(now.Host), strings.Join(what, ", "))
		if !verbose || !slices.Contains(what, "content") {
			continue
		}
		a.printContentDiff(st, now, prev)
	}
	return 0
}

// printContentDiff prints the unified diff between an entry's content before
// a save and at it. Purged content has no diff.
func (a *app) printContentDiff(st *lockbox.Store, now lockbox.EntryState, prev *lockbox.EntryState) {
	var before, after lockbox.Version
	var ok bool
	var err error
	if prev != nil && prev.VersionID != 0 {
		if before, ok, err = versionByID(st, now.ID, prev.VersionID); err != nil || !ok {
			return
		}
	}
	if after, ok, err = versionByID(st, now.ID, now.VersionID); err != nil || !ok {
		return
	}
	fmt.Fprintln(a.stdout)
	if before.Purged || after.Purged {
		fmt.Fprintln(a.stdout, color.Gra4("(content purged; no diff)"))
	} else {
		for _, line := range splitLines([]byte(unifiedDiff(now.Target+" (before)", now.Target+" (after)", before.Content, after.Content))) {
			fmt.Fprintln(a.stdout, diffLine(line))
		}
	}
	fmt.Fprintln(a.stdout)
}

// approval describes one restore, purge, or merge that needs approval
// before it changes the store.
type approval struct {
	action  string // "restore", "purge", or "merge"
	store   string
	save    string // the save a restore returns to
	targets []string
	prompt  string // what a purge asks
}

// confirmApproval is the default approve. A restore or merge goes through. A purge
// needs a terminal and a yes to its prompt. A Touch ID check can go here.
func (a *app) confirmApproval(req approval) error {
	if req.action != "purge" {
		return nil
	}
	if !a.isTerminal() {
		return errors.New("purge needs a terminal to confirm; it has no flag to skip the prompt")
	}
	answer, err := a.readLine(req.prompt)
	if err != nil {
		return fmt.Errorf("read answer: %w", err)
	}
	if s := strings.ToLower(strings.TrimSpace(answer)); s != "y" && s != "yes" {
		return errors.New("nothing purged")
	}
	return nil
}

// restoreHint explains a refused restore of one target and what to do next.
func restoreHint(target, save string, err error) string {
	switch {
	case errors.Is(err, lockbox.ErrNoHistory):
		return fmt.Sprintf("save %s is older than the recorded history; pick a later save from `macfit log`", save)
	case errors.Is(err, lockbox.ErrExists):
		return fmt.Sprintf("another live entry holds %s; run `macfit rm %s` first", target, target)
	case errors.Is(err, lockbox.ErrNoContent):
		return fmt.Sprintf("%s held no content at save %s; pick another save from `macfit log %s`", target, save, target)
	case errors.Is(err, lockbox.ErrPurged):
		return fmt.Sprintf("%s's content at save %s was purged and cannot return", target, save)
	}
	return fmt.Sprintf("%s: %s", target, err)
}

// restoreCheck finds, before anything changes, the refusals Restore would
// return for entry e and its state want at the save: another live entry at
// the restored target and host, content that did not exist, or purged content.
func restoreCheck(st *lockbox.Store, all []lockbox.Entry, e lockbox.Entry, want lockbox.EntryState) error {
	if !want.Removed && slices.ContainsFunc(all, func(o lockbox.Entry) bool {
		return o.ID != e.ID && !o.Removed && o.Target == want.Target && o.Host == want.Host
	}) {
		return lockbox.ErrExists
	}
	if want.VersionID == 0 {
		if _, has, err := st.Latest(e.ID); err != nil || has {
			return cmp.Or(err, lockbox.ErrNoContent)
		}
		return nil
	}
	v, ok, err := versionByID(st, e.ID, want.VersionID)
	if err != nil {
		return err
	}
	if ok && v.Purged {
		return lockbox.ErrPurged
	}
	return nil
}

func (a *app) cmdRestore(ref storeRef, args []string) int {
	flags, pos, err := parseArgs(args, []flagSpec{{"-H", "--host", true}, messageFlag})
	if err != nil || len(pos) < 2 {
		a.errorf("restore: usage: macfit restore SAVE TARGET... [-H HOST] [-m TEXT]")
		return 2
	}
	st, err := a.openStore(ref.path)
	if err != nil {
		a.errorf("restore: %s", err)
		return 1
	}
	defer st.Close()
	r, err := resolveSave(st, pos[0])
	if err != nil {
		a.errorf("restore: %s", err)
		return 1
	}
	save := shortID(r.ID)
	atSave, err := st.EntriesAt(r.ID)
	if err != nil {
		a.errorf("restore: %s; nothing restored", restoreHint("", save, err))
		return 1
	}
	all, err := st.AllEntries()
	if err != nil {
		a.errorf("restore: %s", err)
		return 1
	}
	host, explicit := selectHost(flags)
	var picks []lockbox.Entry
	var targets []string
	for _, arg := range pos[1:] {
		pick := a.pickAny(all, arg, host, explicit)
		if pick == nil {
			a.errorf("restore: %s is not registered%s; nothing restored", arg, forHost(host))
			return 1
		}
		idx := slices.IndexFunc(atSave, func(s lockbox.EntryState) bool { return s.ID == pick.ID })
		if idx < 0 {
			a.errorf("restore: %s did not exist at save %s; pick a later save from `macfit log %s`; nothing restored", pick.Target, save, pick.Target)
			return 1
		}
		if err := restoreCheck(st, all, *pick, atSave[idx]); err != nil {
			a.errorf("restore: %s; nothing restored", restoreHint(pick.Target, save, err))
			return 1
		}
		picks = append(picks, *pick)
		targets = append(targets, pick.Target)
	}
	if err := a.approve(approval{action: "restore", store: ref.path, save: r.ID, targets: targets}); err != nil {
		a.errorf("restore: %s; nothing restored", err)
		return 1
	}
	if err := a.ensureHistory(st); err != nil {
		a.errorf("restore: %s; nothing restored", err)
		return 1
	}
	for _, e := range picks {
		if err := st.Restore(e.ID, r.ID); err != nil {
			a.errorf("restore: %s; nothing restored", restoreHint(e.Target, save, err))
			return 1
		}
	}
	action := "restore " + save + " " + strings.Join(targets, " ")
	if explicit {
		action += " -H " + flags["--host"]
	}
	if err := a.save(st, action, flags["--message"]); err != nil {
		a.errorf("restore: %s", err)
		return 1
	}
	for _, e := range picks {
		fmt.Fprintln(a.stdout, status("set", e.Target+forHost(e.Host)+" (in the store, as of save "+save+")"))
	}
	fmt.Fprintln(a.stdout, color.Gra4("the live files are unchanged; run `macfit pull` to see the plan and `macfit pull -f` to write it"))
	return 0
}

func (a *app) cmdPurge(ref storeRef, args []string) int {
	flags, pos, err := parseArgs(args, []flagSpec{{"-H", "--host", true}, messageFlag})
	if err != nil || len(pos) != 1 {
		a.errorf("purge: usage: macfit purge TARGET [-H HOST] [-m TEXT]")
		return 2
	}
	st, err := a.openStore(ref.path)
	if err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	defer st.Close()
	all, err := st.AllEntries()
	if err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	host, explicit := selectHost(flags)
	if live := a.pickEntry(slices.DeleteFunc(slices.Clone(all), func(e lockbox.Entry) bool { return e.Removed }), pos[0], host, explicit); live != nil {
		a.errorf("purge: %s%s is live; run `macfit rm %s` first, then purge it", live.Target, forHost(live.Host), live.Target)
		return 1
	}
	pick := a.pickRemoved(all, pos[0], host, explicit)
	if pick == nil {
		a.errorf("purge: %s has no removed entry%s", pos[0], forHost(host))
		return 1
	}
	versions, err := st.Versions(pick.ID)
	if err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	held := 0
	for _, v := range versions {
		if !v.Purged {
			held++
		}
	}
	if held == 0 {
		a.errorf("purge: %s%s holds no content to purge", pick.Target, forHost(pick.Host))
		return 1
	}
	which := fmt.Sprintf("all %d stored versions", held)
	if held == 1 {
		which = "the only stored version"
	}
	prompt := fmt.Sprintf("Purge erases %s of %s (%s) for good.\n"+
		"Conflict copies, backups, APFS local snapshots, and iCloud file versions still hold the content.\n"+
		"The path and save messages stay in the store.\n"+
		"Purge %s? [y/N] ", which, pick.Target, bindingOf(pick.Host), pick.Target)
	if err := a.approve(approval{action: "purge", store: ref.path, targets: []string{pick.Target}, prompt: prompt}); err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	if err := a.ensureHistory(st); err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	if err := st.Purge(pick.ID); err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	action := "purge " + pick.Target
	if explicit {
		action += " -H " + flags["--host"]
	}
	if err := a.save(st, action, flags["--message"]); err != nil {
		a.errorf("purge: %s", err)
		return 1
	}
	fmt.Fprintln(a.stdout, status("purged", fmt.Sprintf("%s (%s, %s)", pick.Target, bindingOf(pick.Host), versionCount(held))))
	return 0
}

// versionCount renders a number of versions: "1 version" or "N versions".
func versionCount(n int) string {
	if n == 1 {
		return "1 version"
	}
	return fmt.Sprintf("%d versions", n)
}

// copySplit is how one sync conflict copy split from the store.
type copySplit struct {
	path string
	rep  lockbox.DivergenceReport
	err  error
}

// copySplits compares each sync conflict copy beside the store at path with
// the loaded store. A copy that cannot be read carries the error.
func copySplits(path string, key []byte, st *lockbox.Store) []copySplit {
	var out []copySplit
	for _, p := range lockbox.ConflictCopies(path) {
		c := copySplit{path: p}
		other, err := lockbox.Load(p, key)
		if err != nil {
			c.err = err
			out = append(out, c)
			continue
		}
		c.rep, c.err = lockbox.Divergence(st, other)
		other.Close()
		out = append(out, c)
	}
	return out
}

// summary describes the split in one line, without the copy's path.
func (c copySplit) summary() string {
	switch {
	case errors.Is(c.err, lockbox.ErrUnrelated):
		return "shares no save with the store"
	case c.err != nil:
		return "cannot be read: " + c.err.Error()
	}
	if len(c.rep.OnlyB) == 0 {
		return "holds nothing the store lacks; move it aside"
	}
	return fmt.Sprintf("split from the store after save %s (%s); the store holds %d saves the copy lacks; the copy holds %d saves the store lacks; run macfit merge '%s'",
		shortID(c.rep.Common.ID), c.rep.Common.At.Local().Format(time.DateTime), len(c.rep.OnlyA), len(c.rep.OnlyB), c.path)
}

// printSplit prints one copy's split for st: the summary, then each side's
// unique saves, up to splitListCap per side.
func (a *app) printSplit(c copySplit) {
	fmt.Fprintln(a.stdout, color.Gra4("  "+filepath.Base(c.path)+" "+c.summary()))
	if c.err != nil || len(c.rep.OnlyB) == 0 {
		return
	}
	for _, side := range []struct {
		name  string
		saves []lockbox.SaveRecord
	}{{"store", c.rep.OnlyA}, {"copy", c.rep.OnlyB}} {
		for _, r := range side.saves[:min(len(side.saves), splitListCap)] {
			fmt.Fprintln(a.stdout, color.Gra4(fmt.Sprintf("    %-5s  %s  %s  %s", side.name, shortID(r.ID), r.Host, r.Action)))
		}
		if more := len(side.saves) - splitListCap; more > 0 {
			fmt.Fprintln(a.stdout, color.Gra4(fmt.Sprintf("    %-5s  %d more", side.name, more)))
		}
	}
}

// hostKey names a host binding inside a merge key: the host, or "global".
func hostKey(host string) string {
	if host == "" {
		return reservedGlobal
	}
	return host
}

// keyEscaper writes % as %25 and @ as %40, as gkit does in its conflict keys,
// so the one @ in a merge key always splits target from host.
var keyEscaper = strings.NewReplacer("%", "%25", "@", "%40")

// mergeKey is the key merge prints and takes with -k for an entry with this
// target and host: TARGET@HOST, or TARGET@global for a global entry.
func mergeKey(target, host string) string {
	return keyEscaper.Replace(target) + "@" + keyEscaper.Replace(hostKey(host))
}

// splitKeepFlags pulls every -k/--keep KEY=SIDE out of args, since merge
// takes one per conflict. The rest goes to parseArgs.
func splitKeepFlags(args []string) (map[string]lockbox.Side, []string, error) {
	keeps := map[string]lockbox.Side{}
	var rest []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		var val string
		switch {
		case arg == "-k" || arg == "--keep":
			if i+1 >= len(args) {
				return nil, nil, fmt.Errorf("%s needs KEY=this or KEY=other", arg)
			}
			val = args[i+1]
			i++
		case strings.HasPrefix(arg, "--keep="):
			val = strings.TrimPrefix(arg, "--keep=")
		default:
			rest = append(rest, arg)
			continue
		}
		eq := strings.LastIndex(val, "=")
		if eq <= 0 {
			return nil, nil, fmt.Errorf("-k %q is not KEY=this or KEY=other", val)
		}
		switch val[eq+1:] {
		case "this":
			keeps[val[:eq]] = lockbox.KeepThis
		case "other":
			keeps[val[:eq]] = lockbox.KeepOther
		default:
			return nil, nil, fmt.Errorf("-k %q picks %q; the side is this or other", val, val[eq+1:])
		}
	}
	return keeps, rest, nil
}

// mergeConflict is one gkit merge conflict with the key macfit prints and
// takes with -k, and the line that describes it.
type mergeConflict struct {
	lockbox.Conflict
	key  string
	line string
}

// describeConflicts gives each gkit conflict macfit's key from mergeKey. An
// entry both copies changed is keyed by its target and host at the shared
// save, and its line shows both sides now.
func describeConflicts(st *lockbox.Store, shared string, conflicts []lockbox.Conflict) ([]mergeConflict, error) {
	atShared, err := st.EntriesAt(shared)
	if err != nil {
		return nil, err
	}
	all, err := st.AllEntries()
	if err != nil {
		return nil, err
	}
	var out []mergeConflict
	for _, c := range conflicts {
		m := mergeConflict{Conflict: c, key: mergeKey(c.Target, c.Host)}
		other := mergeKey(c.Target, c.Host)
		m.line = fmt.Sprintf("this copy and the other copy both hold %s", other)
		// gkit reports an entry each copy added on its own as one changed
		// entry when both got the same id; it did not exist at the shared
		// save, so it reads as two copies holding one target.
		shared := slices.IndexFunc(atShared, func(s lockbox.EntryState) bool { return s.ID == c.ThisID })
		if c.ThisID != 0 && c.ThisID == c.OtherID && shared >= 0 {
			m.key = mergeKey(atShared[shared].Target, atShared[shared].Host)
			this := "removed"
			if i := slices.IndexFunc(all, func(e lockbox.Entry) bool { return e.ID == c.ThisID }); i >= 0 && !all[i].Removed {
				this = mergeKey(all[i].Target, all[i].Host)
			}
			m.line = fmt.Sprintf("both copies changed this entry: this %s, other %s", this, other)
		}
		out = append(out, m)
	}
	return out, nil
}

// planMerge finds every conflict a merge of other into probe would meet with
// the -k choices in keeps, translating macfit keys to gkit keys. A gkit merge
// that stops on conflicts changes nothing, so probe stays as loaded until the
// merge would succeed. It returns the gkit choices, the conflicts still
// without a side, and the macfit keys that matched a conflict.
func planMerge(probe, other *lockbox.Store, keeps map[string]lockbox.Side) (map[string]lockbox.Side, []mergeConflict, map[string]bool, lockbox.MergeResult, error) {
	rep, err := lockbox.Divergence(probe, other)
	if err != nil {
		return nil, nil, nil, lockbox.MergeResult{}, err
	}
	choices := map[string]lockbox.Side{}
	used := map[string]bool{}
	for {
		res, err := probe.Merge(other, choices)
		if !errors.Is(err, lockbox.ErrConflicts) {
			return choices, nil, used, res, err
		}
		described, derr := describeConflicts(probe, rep.Common.ID, res.Conflicts)
		if derr != nil {
			return nil, nil, nil, lockbox.MergeResult{}, derr
		}
		var open []mergeConflict
		added := false
		for _, c := range described {
			side, ok := keeps[c.key]
			if !ok {
				open = append(open, c)
				continue
			}
			used[c.key] = true
			if _, set := choices[c.Key]; !set {
				choices[c.Key] = side
				added = true
			}
		}
		if !added {
			return choices, open, used, res, nil
		}
	}
}

// mergeHint explains a gkit refusal to merge and what to do next.
func mergeHint(copyPath string, err error) string {
	switch {
	case errors.Is(err, lockbox.ErrUnrelated):
		return copyPath + " shares no save with the store, so it cannot merge"
	case errors.Is(err, lockbox.ErrNoHistory):
		return copyPath + " split before the store recorded its history, so it cannot merge"
	case errors.Is(err, lockbox.ErrMerged):
		return copyPath + " was merged before and has saves since; move it aside"
	}
	return err.Error()
}

func (a *app) cmdMerge(ref storeRef, args []string) int {
	keeps, rest, err := splitKeepFlags(args)
	if err != nil {
		a.errorf("merge: %s", err)
		return 2
	}
	flags, pos, err := parseArgs(rest, []flagSpec{messageFlag})
	if err != nil || len(pos) != 1 {
		a.errorf("merge: usage: macfit merge COPY [-k KEY=this|other]... [-m TEXT]")
		return 2
	}
	copyPath, err := absPath(pos[0])
	if err != nil {
		a.errorf("merge: %s", err)
		return 1
	}
	if copyPath == ref.path {
		a.errorf("merge: %s is the store itself; name a sync conflict copy beside it", pos[0])
		return 1
	}
	st, err := a.openStore(ref.path)
	if err != nil {
		a.errorf("merge: %s", err)
		return 1
	}
	defer st.Close()
	key, err := a.keys.Get(lockbox.KeyIDString(st.Header.KeyID))
	if err != nil {
		a.errorf("merge: %s", err)
		return 1
	}
	load := func(path string) (*lockbox.Store, error) {
		s, err := lockbox.Load(path, key)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", path, err)
		}
		return s, nil
	}
	probe, err := load(ref.path)
	if err != nil {
		a.errorf("merge: %s; nothing saved", err)
		return 1
	}
	defer probe.Close()
	other, err := load(copyPath)
	if err != nil {
		a.errorf("merge: %s; nothing saved", err)
		return 1
	}
	defer other.Close()
	choices, open, used, res, err := planMerge(probe, other, keeps)
	if err != nil {
		a.errorf("merge: %s; nothing saved", mergeHint(pos[0], err))
		return 1
	}
	for k := range keeps {
		if !used[k] {
			a.errorf("merge: -k %s names no conflict; nothing saved", k)
			return 1
		}
	}
	if len(open) > 0 {
		for _, c := range open {
			a.errorf("merge: conflict %s: %s", c.key, c.line)
		}
		a.errorf("merge: nothing saved; pick a side for each conflict with -k 'KEY=this' or -k 'KEY=other'")
		return 1
	}
	if len(res.Merged) == 0 {
		fmt.Fprintf(a.stdout, "%s holds nothing the store lacks; nothing to merge, so move it aside\n", pos[0])
		return 0
	}
	if err := a.approve(approval{action: "merge", store: ref.path, targets: []string{copyPath}}); err != nil {
		a.errorf("merge: %s; nothing saved", err)
		return 1
	}
	res, err = st.Merge(other, choices)
	if err != nil {
		a.errorf("merge: %s; nothing saved", mergeHint(pos[0], err))
		return 1
	}
	if err := a.save(st, "merge "+pos[0], flags["--message"]); err != nil {
		a.errorf("merge: %s", err)
		return 1
	}
	for _, e := range res.Applied {
		fmt.Fprintln(a.stdout, status("merged", e.Target+forHost(e.Host)))
	}
	fmt.Fprintf(a.stdout, "merged %s; move it aside, then run `macfit pull` to see what changes on this Mac\n", pos[0])
	return 0
}
