//go:build !windows

package pipewisp

// This file selects /bin/sh and defines the Unix hook process-group boundary.

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

type hookBoundary struct {
	//declscope:shared(test)
	rootExited bool
	//declscope:shared(test)
	killGroup func(int) error
	//declscope:private
	pgid int
	//declscope:private
	tracked bool
}

func newShellCommand(command string) *exec.Cmd {
	hook := exec.Command("/bin/sh", "-c", command)
	// A private process group gives ordinary descendants the same cancellation
	// boundary as the shell without affecting processes outside this hook.
	hook.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return hook
}

func newHookBoundary() (*hookBoundary, error) {
	return &hookBoundary{killGroup: func(pgid int) error {
		return syscall.Kill(-pgid, syscall.SIGKILL)
	}}, nil
}

func (boundary *hookBoundary) start(hook *exec.Cmd) error {
	if err := hook.Start(); err != nil {
		return err
	}
	boundary.pgid = hook.Process.Pid
	boundary.tracked = true
	return nil
}

func (boundary *hookBoundary) stop(hook *exec.Cmd) error {
	if hook.Process == nil {
		boundary.rootExited = true
		boundary.tracked = false
		return os.ErrProcessDone
	}
	running, checkErr := boundary.hasRunningProcesses()
	if checkErr != nil {
		return checkErr
	}
	if !running {
		boundary.rootExited = true
		return os.ErrProcessDone
	}
	// Stop the shell from resuming after a child dies in the group kill.
	// Killing it individually first can leave a zombie-only group, for
	// which macOS can return EPERM instead of delivering the group signal.
	rootErr := hook.Process.Signal(syscall.SIGSTOP)
	if errors.Is(rootErr, os.ErrProcessDone) {
		boundary.rootExited = true
	}
	groupErr := boundary.killGroup(boundary.pgid)
	if groupErr != nil && !boundary.rootExited {
		// Even on ESRCH, do not leave a stopped shell blocking Cmd.Wait.
		// Keep real group errors so failures to stop descendants are visible.
		killErr := hook.Process.Kill()
		if rootErr == nil {
			rootErr = killErr
		} else if !errors.Is(killErr, os.ErrProcessDone) {
			rootErr = errors.Join(rootErr, killErr)
		}
	}
	if groupErr == nil || errors.Is(groupErr, syscall.ESRCH) {
		boundary.tracked = false
	}
	// A naturally exited root can still own descendants. A successful group
	// kill is cancellation even when only the descendants were stopped.
	if groupErr == nil && errors.Is(rootErr, os.ErrProcessDone) {
		return nil
	}
	return combineHookStopErrors(rootErr, groupErr)
}

func (boundary *hookBoundary) hasRunningProcesses() (bool, error) {
	if !boundary.tracked || boundary.pgid <= 0 {
		return false, nil
	}
	if err := syscall.Kill(-boundary.pgid, syscall.Signal(0)); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			// Once the group is observed empty, forget its identifier before
			// a later shutdown/timeout can mistake a reused PGID for this hook.
			boundary.tracked = false
			return false, nil
		}
		if errors.Is(err, syscall.EPERM) {
			return true, nil
		}
		return false, err
	}
	return true, nil
}

func (boundary *hookBoundary) killedRoot(state *os.ProcessState) bool {
	return !boundary.rootExited && processStateKilledByPipewisp(state)
}

func (boundary *hookBoundary) close() {
	boundary.tracked = false
	boundary.pgid = 0
}

func combineHookStopErrors(rootErr, groupErr error) error {
	var stopErrors []error
	if rootErr != nil && !errors.Is(rootErr, os.ErrProcessDone) {
		stopErrors = append(stopErrors, rootErr)
	}
	if groupErr != nil && !errors.Is(groupErr, syscall.ESRCH) {
		stopErrors = append(stopErrors, groupErr)
	}
	if len(stopErrors) > 0 {
		return errors.Join(stopErrors...)
	}
	if errors.Is(rootErr, os.ErrProcessDone) {
		return os.ErrProcessDone
	}
	return nil
}
