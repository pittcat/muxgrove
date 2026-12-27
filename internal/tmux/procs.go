package tmux

import (
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// ProcessTree is a snapshot of the OS process table used to find processes
// running inside a tmux pane even when pane_current_command reports the wrapper shell.
type ProcessTree struct {
	comm     map[int]string
	children map[int][]int
}

func SnapshotProcessTree(ctx context.Context) *ProcessTree {
	t := &ProcessTree{comm: map[int]string{}, children: map[int][]int{}}
	out, err := exec.CommandContext(ctx, "ps", "-ax", "-o", "pid=,ppid=,comm=").Output()
	if err != nil {
		return t
	}
	for _, line := range strings.Split(string(out), "\n") {
		parts := strings.Fields(line)
		if len(parts) < 3 {
			continue
		}
		pid, err1 := strconv.Atoi(parts[0])
		ppid, err2 := strconv.Atoi(parts[1])
		if err1 != nil || err2 != nil {
			continue
		}
		comm := ""
		rest := strings.TrimSpace(line)
		if i := strings.IndexAny(rest, " \t"); i >= 0 {
			rest = strings.TrimLeft(rest[i:], " \t")
			if j := strings.IndexAny(rest, " \t"); j >= 0 {
				comm = strings.TrimSpace(rest[j:])
			}
		}
		t.comm[pid] = comm
		t.children[ppid] = append(t.children[ppid], pid)
	}
	return t
}

func (t *ProcessTree) HasNamedProcess(rootPID int, names ...string) bool {
	if t == nil || rootPID <= 0 || len(t.comm) == 0 {
		return false
	}
	match := func(pid int) bool {
		c := t.comm[pid]
		base := filepath.Base(c)
		for _, n := range names {
			if n == "" {
				continue
			}
			if c == n || base == n || strings.HasSuffix(c, "/"+n) {
				return true
			}
		}
		return false
	}
	seen := map[int]bool{}
	stack := []int{rootPID}
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		if match(pid) {
			return true
		}
		stack = append(stack, t.children[pid]...)
	}
	return false
}

func (t *ProcessTree) PaneHasProcess(p PaneInfo, names ...string) bool {
	if p.Dead {
		return false
	}
	if t != nil && len(t.comm) > 0 {
		return t.HasNamedProcess(p.PID, names...)
	}
	for _, n := range names {
		if n != "" && strings.Contains(p.Command, n) {
			return true
		}
	}
	return false
}
