// Package shell says which shell runs the commands of the bash tool, a "!" line and the background jobs: bash,
// or PowerShell on Windows. A bash found there is WSL's, which is another system, with its own files and programs.
package shell

import (
	"os/exec"
	"runtime"
	"sync"
)

// Shell is a program that runs commands.
type Shell struct {
	Name       string // as the model and the user read it
	Program    string // what to start
	PowerShell bool
	Old        bool // Windows PowerShell 5.1, which has no && or ||
}

// Current is the shell used on this machine.
var Current = sync.OnceValue(func() Shell { return choose(runtime.GOOS, exec.LookPath) })

func choose(goos string, look func(string) (string, error)) Shell {
	if goos != "windows" {
		return Shell{Name: "bash", Program: "bash"}
	}
	if p, err := look("pwsh.exe"); err == nil {
		return Shell{Name: "PowerShell 7", Program: p, PowerShell: true}
	}
	return Shell{Name: "Windows PowerShell 5.1", Program: "powershell.exe", PowerShell: true, Old: true}
}

// The lines around a command for PowerShell. Before it: UTF-8 output, where 5.1 writes the console's old code
// page, and no progress bars. After it, on a line of its own so a comment at the command's end can't take it in:
// the exit code, which PowerShell keeps to itself. Not with exit: PowerShell holds a table back for a moment, to
// size its columns, and exit drops it, so Get-Location printed nothing.
const (
	before = `$ProgressPreference = 'SilentlyContinue'; try { [Console]::OutputEncoding = $OutputEncoding = New-Object Text.UTF8Encoding $false } catch {}` + "\n"
	after  = "\n$Host.SetShouldExit($(if ($?) { 0 } elseif ($LASTEXITCODE) { $LASTEXITCODE } else { 1 }))"
)

// Args are the program's arguments to run command.
func (s Shell) Args(command string) []string {
	if s.PowerShell {
		return []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", before + command + after}
	}
	return []string{"-c", command}
}
