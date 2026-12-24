package permissions

import (
	"regexp"
	"strings"
)

// What an "always" answer covers for a PowerShell command, as grant.go has it for bash. PowerShell has more ways
// to run one thing inside another, so a command with any of their marks is not remembered.

// psWrappers run what their arguments say, or start a program on its own.
var psWrappers = map[string]bool{
	"powershell": true, "pwsh": true, "cmd": true, "wsl": true, "bash": true, "sh": true, "sudo": true, "runas": true, "ssh": true,
	"invoke-expression": true, "iex": true, "invoke-command": true, "icm": true, "start-process": true, "start": true, "saps": true,
	"start-job": true, "sajb": true, "foreach-object": true, "foreach": true, "%": true, "invoke-item": true, "ii": true,
	"set-alias": true, "sal": true, "new-alias": true, "nal": true, "rundll32": true, "mshta": true, "wscript": true, "cscript": true,
	"forfiles": true, "wmic": true, "schtasks": true, "msiexec": true, "import-module": true, "ipmo": true,
}

var (
	psHarmless  = regexp.MustCompile(`(?i)[0-9*]?>&1|[0-9*]?>>?\s*\$null\b`)
	psSeparator = regexp.MustCompile(`\|\||&&|[;|\r\n]`)
)

func powershellKinds(input string) (kinds []string, why string) {
	input = psHarmless.ReplaceAllString(input, " ")
	if strings.Contains(input, ">") {
		return nil, "it writes to a file"
	}
	if strings.ContainsAny(psSeparator.ReplaceAllString(input, " "), "(){}`&") {
		return nil, "it may run a command inside a command"
	}
	seen := map[string]bool{}
	for _, part := range psSeparator.Split(input, -1) {
		f := strings.Fields(part)
		if len(f) == 0 {
			continue
		}
		// Case and .exe don't make another command.
		name := strings.TrimSuffix(strings.ToLower(f[0]), ".exe")
		switch {
		case name == "" || name == "." || strings.ContainsAny(name[:1], `$["'@#`):
			return nil, "it doesn't begin with a command's name"
		case psWrappers[name[strings.LastIndexAny(name, `\/`)+1:]]:
			return nil, name + " runs whatever follows it"
		}
		f[0] = name
		k, why := kind(f) // Unix's tools may be there too
		if why != "" {
			return nil, why
		}
		if !seen[k] {
			seen[k] = true
			kinds = append(kinds, k)
		}
	}
	if len(kinds) == 0 {
		return nil, "there's no command"
	}
	return kinds, ""
}
