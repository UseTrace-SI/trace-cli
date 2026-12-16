//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL                 = windows.NewLazySystemDLL("kernel32.dll")
	procSetInformationJobObject = kernel32DLL.NewProc("SetInformationJobObject")
	procQueryInformationJobObj  = kernel32DLL.NewProc("QueryInformationJobObject")
)

// Job is a Windows job object. A process started in a job, and every
// process it starts in turn, belongs to the job and can be terminated with
// it, even after the first process has exited.
type Job struct {
	mu     sync.Mutex
	handle windows.Handle
}

// NewJob creates an empty job. With killOnClose the system terminates the
// processes of the job when its handle is closed, which also happens when
// the process that created the job ends.
func NewJob(killOnClose bool) (*Job, error) {
	handle, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("creating job object: %w", err)
	}
	if killOnClose {
		if err := procSetInformationJobObject.Find(); err != nil {
			windows.CloseHandle(handle)
			return nil, fmt.Errorf("configuring job object: %w", err)
		}
		var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
		r1, _, callErr := syscall.SyscallN(
			procSetInformationJobObject.Addr(),
			uintptr(handle),
			uintptr(windows.JobObjectExtendedLimitInformation),
			uintptr(unsafe.Pointer(&limits)),
			unsafe.Sizeof(limits),
		)
		runtime.KeepAlive(&limits)
		if r1 == 0 {
			windows.CloseHandle(handle)
			if callErr != 0 {
				return nil, fmt.Errorf("configuring job object: %w", callErr)
			}
			return nil, errors.New("configuring job object: SetInformationJobObject failed")
		}
	}
	return &Job{handle: handle}, nil
}

// Start starts cmd inside the job. The process is created suspended and
// resumed only once it belongs to the job, so that no process it starts can
// be outside the job. If that fails, the process is killed and an error
// returned: the command never runs outside the job.
func (j *Job) Start(cmd *exec.Cmd) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return errors.New("job object is closed")
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if err := cmd.Start(); err != nil {
		return err
	}
	if err := j.adopt(uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("starting %s in a job: %w", cmd.Path, err)
	}
	return nil
}

// adopt assigns the suspended process pid to the job and resumes it. The
// caller holds the process open, so pid cannot have been recycled.
func (j *Job) adopt(pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("opening process: %w", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(j.handle, process); err != nil {
		return fmt.Errorf("assigning process to job: %w", err)
	}
	return resumeProcess(pid)
}

// resumeProcess resumes the threads of a process created suspended.
func resumeProcess(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("listing threads: %w", err)
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	resumed := 0
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return fmt.Errorf("opening thread: %w", err)
		}
		_, err = windows.ResumeThread(thread)
		windows.CloseHandle(thread)
		if err != nil {
			return fmt.Errorf("resuming thread: %w", err)
		}
		resumed++
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return fmt.Errorf("listing threads: %w", err)
	}
	if resumed == 0 {
		return errors.New("process has no thread to resume")
	}
	return nil
}

// jobAccounting is JOBOBJECT_BASIC_ACCOUNTING_INFORMATION.
type jobAccounting struct {
	TotalUserTime             int64
	TotalKernelTime           int64
	ThisPeriodTotalUserTime   int64
	ThisPeriodTotalKernelTime int64
	TotalPageFaultCount       uint32
	TotalProcesses            uint32
	ActiveProcesses           uint32
	TotalTerminatedProcesses  uint32
}

// Terminate ends every process in the job. It returns os.ErrProcessDone
// when the job has no process left, or has been closed.
func (j *Job) Terminate() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return os.ErrProcessDone
	}
	if err := procQueryInformationJobObj.Find(); err == nil {
		var accounting jobAccounting
		r1, _, _ := syscall.SyscallN(
			procQueryInformationJobObj.Addr(),
			uintptr(j.handle),
			uintptr(windows.JobObjectBasicAccountingInformation),
			uintptr(unsafe.Pointer(&accounting)),
			unsafe.Sizeof(accounting),
			0,
		)
		runtime.KeepAlive(&accounting)
		if r1 != 0 && accounting.ActiveProcesses == 0 {
			return os.ErrProcessDone
		}
	}
	return windows.TerminateJobObject(j.handle, 1)
}

// Close closes the handle of the job. Its processes keep running unless the
// job was created with killOnClose.
func (j *Job) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil
	}
	err := windows.CloseHandle(j.handle)
	j.handle = 0
	return err
}

// InterruptProcessGroup sends Ctrl+Break to the console process group led
// by pid, the only request to stop that Windows delivers to another process
// group. It reaches only processes that share the caller's console and
// fails when the caller has none.
func InterruptProcessGroup(pid int) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(pid))
}

// ProcessGroup runs a command at the head of its own process group, so the
// command and the processes it starts can be stopped together. On Windows
// the group is a console process group, which Ctrl+C typed at the caller's
// console does not reach, inside a job.
type ProcessGroup struct {
	cmd *exec.Cmd
	// mu makes Kill wait for a Start in progress: a command canceled while
	// it starts is then killed with its job, not missed.
	mu  sync.Mutex
	job *Job
}

// NewProcessGroup prepares cmd, which must not have been started, to lead a
// new process group. Start the command with Start or Run, not with the
// methods of cmd.
func NewProcessGroup(cmd *exec.Cmd) *ProcessGroup {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP
	return &ProcessGroup{cmd: cmd}
}

// Start starts the command like cmd.Start.
func (g *ProcessGroup) Start() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	job, err := NewJob(false)
	if err != nil {
		return err
	}
	if err := job.Start(g.cmd); err != nil {
		job.Close()
		return err
	}
	g.job = job
	return nil
}

// Run starts the command and waits for it like cmd.Run.
func (g *ProcessGroup) Run() error {
	if err := g.Start(); err != nil {
		return err
	}
	defer g.Close()
	return g.cmd.Wait()
}

// Kill forcibly stops every process in the group. It returns
// os.ErrProcessDone when no process of the group is left.
func (g *ProcessGroup) Kill() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job == nil {
		return os.ErrProcessDone
	}
	return g.job.Terminate()
}

// Close releases the resources of the group without stopping its processes.
func (g *ProcessGroup) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.job == nil {
		return nil
	}
	err := g.job.Close()
	g.job = nil
	return err
}
