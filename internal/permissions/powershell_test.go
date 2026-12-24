package permissions

import (
	"strings"
	"testing"
)

func TestPowerShellKinds(t *testing.T) {
	for in, want := range map[string]string{
		"Get-ChildItem -Recurse *.go | Select-Object -First 5": "get-childitem, select-object",
		"git status; git.exe STATUS":                           "git status, git STATUS",
		"go test ./... 2>&1 | Select-String FAIL":              "go test, select-string",
		"Get-Item x 2>$null":                                   "get-item",
		"git add . && git commit -m 'x'":                       "git add, git commit",
		`.\build.ps1 -Fast`:                                    `.\build.ps1`,
		// Each of these could run, or hide, another command.
		"Get-ChildItem | ForEach-Object { Remove-Item $_ }": "",
		"Get-ChildItem | % Delete":                          "",
		"Get-Item (Remove-Item x)":                          "",
		"Write-Output $(Remove-Item x)":                     "",
		"& 'C:\\x.exe'":                                     "",
		". .\\x.ps1":                                        "",
		"iex 'rm x'":                                        "",
		"IEX 'rm x'":                                        "",
		"C:\\Windows\\System32\\cmd.exe /c del x":           "",
		"powershell -enc AAAA":                              "",
		"$x = 5":                                            "",
		"[IO.File]::Delete":                                 "",
		"Get-ChildItem | xargs rm":                          "",
		"find . -delete":                                    "",
		"r`m x":                                             "",
		"Get-Content a > b":                                 "",
		"git -C x push":                                     "",
		".exe":                                              "",
		"":                                                  "",
	} {
		kinds, why := shellKinds(in, true)
		if got := strings.Join(kinds, ", "); got != want || (want == "") != (why != "") {
			t.Errorf("%q: %q (%s), want %q", in, got, why, want)
		}
	}
}

func TestPowerShellRulesTakeAnyCase(t *testing.T) {
	for _, tc := range []struct {
		tool, input string
		ps, want    bool
	}{
		{"bash", "remove-item C:\\x", true, true}, {"bash", "Remove-Item C:\\x", true, true},
		{"bash", "remove-item x", false, false}, {"write_file", "remove-item x", true, false},
	} {
		if got := contains(tc.tool, tc.input, "Remove-Item", tc.ps); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}
