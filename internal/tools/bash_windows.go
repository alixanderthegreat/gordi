package tools

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// detach runs cmd with a console of its own that shows no window, so nothing it starts can write or prompt over
// the TUI. Windows has no process groups to kill: started, to call once cmd runs, puts it in a job, which takes
// in whatever it starts from then on, and cancelling cmd ends the job. The shell needs far longer to come up
// than that call, so nothing gets away before it. ended, once cmd is done, lets the job go.
func detach(cmd *exec.Cmd) (started func() error, ended func()) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	inJob := make(chan windows.Handle, 1)
	cmd.Cancel = func() error {
		job := <-inJob
		if job == 0 {
			return cmd.Process.Kill()
		}
		defer windows.CloseHandle(job)
		return windows.TerminateJobObject(job, 1)
	}
	started = func() error {
		job, err := newJob(cmd.Process.Pid)
		inJob <- job
		return err
	}
	ended = func() {
		select {
		case job := <-inJob:
			windows.CloseHandle(job)
		default: // it was cancelled
		}
	}
	return started, ended
}

// newJob is a job holding the process pid. What it leaves running when it ends by itself runs on, as on Unix.
func newJob(pid int) (windows.Handle, error) {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(process)
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}
