//go:build !windows

package outpost

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
)

// newProc runs command through the configured shell as the agent user, in
// its own process group so the whole tree can be killed. Running as root,
// it switches to the user; otherwise it must already be that user (for
// trying the outpost out unprivileged).
func (o *Outpost) newProc(command string, env []string) (*proc, error) {
	u, err := user.Lookup(o.cfg.User)
	if err != nil {
		return nil, err
	}
	shell := o.cfg.Shell
	cmd := exec.Command(shell[0], append(shell[1:], command)...)
	cmd.Dir = u.HomeDir
	cmd.Env = append([]string{
		"HOME=" + u.HomeDir,
		"USER=" + u.Username,
		"LOGNAME=" + u.Username,
		"SHELL=" + shell[0],
		"PATH=" + o.cfg.Path,
		"LANG=C.UTF-8",
	}, env...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if os.Geteuid() == 0 {
		uid, err := strconv.ParseUint(u.Uid, 10, 32)
		if err != nil {
			return nil, err
		}
		gid, err := strconv.ParseUint(u.Gid, 10, 32)
		if err != nil {
			return nil, err
		}
		groupIDs, err := u.GroupIds()
		if err != nil {
			return nil, err
		}
		var groups []uint32
		for _, g := range groupIDs {
			if n, err := strconv.ParseUint(g, 10, 32); err == nil {
				groups = append(groups, uint32(n))
			}
		}
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: groups}
	} else if cur, err := user.Current(); err != nil || cur.Uid != u.Uid {
		return nil, fmt.Errorf("the outpost must run as root to run commands as %s", o.cfg.User)
	}

	return &proc{
		cmd: cmd,
		kill: func() {
			if cmd.Process != nil {
				syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			}
		},
		cleanup: func() {},
	}, nil
}
