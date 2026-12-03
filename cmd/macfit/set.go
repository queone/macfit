package main

import (
	"errors"
	"fmt"
	"os"
	"os/user"
	"regexp"
	"slices"
	"strconv"
	"syscall"

	"github.com/queone/gkit/lockbox"
)

// bindingFor resolves the host a new entry binds to: -H, -g, or this Mac.
func (a *app) bindingFor(host string, explicit, global bool) (string, error) {
	switch {
	case global:
		return "", nil
	case explicit:
		return host, nil
	case a.host == "":
		return "", errors.New("this Mac's hostname is unknown; pass -H HOST or -g")
	}
	return a.host, nil
}

// bindingOf names a binding for output: "host np10" or "global".
func bindingOf(host string) string {
	if host == "" {
		return "global"
	}
	return "host " + host
}

// fileOwnership captures a live file's owner and group, by id and by name.
// A name that cannot be looked up falls back to the numeric id.
func fileOwnership(info os.FileInfo) lockbox.Ownership {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return lockbox.UnknownOwnership
	}
	own := lockbox.Ownership{UID: int64(st.Uid), GID: int64(st.Gid)}
	own.Owner = strconv.FormatInt(own.UID, 10)
	own.Group = strconv.FormatInt(own.GID, 10)
	if u, err := user.LookupId(own.Owner); err == nil && u.Username != "" {
		own.Owner = u.Username
	}
	if g, err := user.LookupGroupId(own.Group); err == nil && g.Name != "" {
		own.Group = g.Name
	}
	return own
}

var modePattern = regexp.MustCompile(`^0?[0-7]{3}$`)

// parseMode reads a file mode given as three or four octal digits.
func parseMode(s string) (os.FileMode, error) {
	if !modePattern.MatchString(s) {
		return 0, fmt.Errorf("mode %q is not three or four octal digits", s)
	}
	n, err := strconv.ParseUint(s, 8, 32)
	if err != nil {
		return 0, err
	}
	return os.FileMode(n), nil
}

// cmdSet changes one existing entry's Mac binding or stored mode.
func (a *app) cmdSet(ref storeRef, args []string) int {
	flags, pos, err := parseArgs(args, []flagSpec{
		{"-H", "--host", true}, {"-g", "--global", false}, {"-M", "--mode", true}, {"-F", "--from", true}, messageFlag,
	})
	newHost, hasHost := flags["--host"]
	global := flags["--global"] == "true"
	modeStr, hasMode := flags["--mode"]
	from, hasFrom := flags["--from"]
	if err != nil || len(pos) != 1 || (hasHost && global) || (!hasHost && !global && !hasMode) {
		a.errorf("set: usage: macfit set TARGET [-H HOST | -g] [-M MODE] [-F HOST|global] [-m TEXT]")
		return 2
	}
	if hasHost && newHost == reservedGlobal {
		a.errorf("set: %s is reserved for entries on every Mac; use -g", reservedGlobal)
		return 2
	}
	message := flags["--message"]
	if modePattern.MatchString(message) {
		// set -m set the mode before -m became the message flag.
		a.errorf("set: -m is the save message now; to set the mode, use -M %s", message)
		return 2
	}
	var mode os.FileMode
	if hasMode {
		if mode, err = parseMode(modeStr); err != nil {
			a.errorf("set: %s", err)
			return 2
		}
	}
	st, err := a.openStore(ref.path)
	if err != nil {
		a.errorf("set: %s", err)
		return 1
	}
	defer st.Close()
	all, err := st.Entries()
	if err != nil {
		a.errorf("set: %s", err)
		return 1
	}
	var pick *lockbox.Entry
	if hasFrom {
		fromHost := from
		if from == "global" {
			fromHost = ""
		}
		pick = a.pickEntry(all, pos[0], fromHost, true)
	} else {
		pick = a.pickEntry(all, pos[0], "", false)
	}
	if pick == nil {
		if hasFrom {
			a.errorf("set: %s is not registered as %s", pos[0], bindingOf(map[bool]string{true: "", false: from}[from == "global"]))
		} else {
			a.errorf("set: %s is not registered", pos[0])
		}
		return 1
	}
	newBinding := pick.Host
	if hasHost || global {
		newBinding = ""
		if hasHost {
			newBinding = newHost
		}
	}
	if newBinding != pick.Host && slices.ContainsFunc(all, func(e lockbox.Entry) bool { return e.Target == pick.Target && e.Host == newBinding }) {
		a.errorf("set: %s already has an entry that is %s", pick.Target, bindingOf(newBinding))
		return 1
	}
	if err := a.ensureHistory(st); err != nil {
		a.errorf("set: %s", err)
		return 1
	}
	if hasHost || global {
		target := newBinding
		if target != pick.Host {
			err := st.SetHost(pick.ID, target)
			if errors.Is(err, lockbox.ErrExists) {
				a.errorf("set: %s already has an entry that is %s", pick.Target, bindingOf(target))
				return 1
			}
			if err != nil {
				a.errorf("set: %s", err)
				return 1
			}
			pick.Host = target
		}
	}
	action := "set " + pick.Target
	if hasFrom {
		action += " -F " + from
	}
	switch {
	case hasHost:
		action += " -H " + newHost
	case global:
		action += " -g"
	}
	if hasMode {
		if err := st.SetMode(pick.ID, mode); err != nil {
			a.errorf("set: %s", err)
			return 1
		}
		pick.Mode = mode.Perm()
		action += fmt.Sprintf(" -M %04o", pick.Mode)
	}
	if err := a.save(st, action, message); err != nil {
		a.errorf("set: %s", err)
		return 1
	}
	fmt.Fprintln(a.stdout, status("set", fmt.Sprintf("%s (%s, mode %04o)", pick.Target, bindingOf(pick.Host), pick.Mode)))
	return 0
}
