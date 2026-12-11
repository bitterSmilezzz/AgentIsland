package installed

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ScanCLIs reports the lowercase names that resolve to an executable in PATH
// or one of the extra install directories.
func ScanCLIs(names []string) map[string]bool {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	home, _ := os.UserHomeDir()
	dirs = append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "bin"), "/opt/homebrew/bin", "/usr/local/bin")
	found := map[string]bool{}
	for _, name := range names {
		for _, dir := range dirs {
			// The candidate set is platform-specific: Windows resolves `codex` to
			// `codex.exe`, so Stat on the bare name would never find it.
			matched := false
			for _, candidateName := range candidateNames(name) {
				candidate := filepath.Join(dir, candidateName)
				info, err := os.Stat(candidate)
				// !info.IsDir() belongs here, at the shared call site: a directory named
				// like the command carries the execute bits on POSIX, so the platform
				// predicate alone would report a folder as an installed program.
				if err == nil && !info.IsDir() && executableInPath(info, candidateName) {
					matched = true
					break
				}
			}
			if matched {
				found[strings.ToLower(name)] = true
				break
			}
		}
	}
	return found
}

var bundleIDPattern = regexp.MustCompile(`(?s)<key>\s*CFBundleIdentifier\s*</key>\s*<string>([^<]+)</string>`)

// ScanBundles reads XML Info.plist files under the application directories.
// A binary plist or unreadable file marks the scan as unable to prove absence.
func ScanBundles(dirs []string) (map[string]bool, bool) {
	ids := map[string]bool{}
	unreadable := 0
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if !strings.HasSuffix(entry.Name(), ".app") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(dir, entry.Name(), "Contents", "Info.plist"))
			if err != nil {
				unreadable++
				continue
			}
			if strings.HasPrefix(string(data), "bplist00") {
				unreadable++
				continue
			}
			match := bundleIDPattern.FindSubmatch(data)
			if len(match) != 2 {
				unreadable++
				continue
			}
			ids[strings.ToLower(string(match[1]))] = true
		}
	}
	return ids, unreadable == 0
}

// Apps caches one scan; the zero value is not warmed.
type Apps struct {
	CLIs            map[string]bool
	Bundles         map[string]bool
	CanProveAbsence bool
	Warmed          bool
	LastRefresh     time.Time
}

func (a *Apps) Refresh(cliNames []string) {
	home, _ := os.UserHomeDir()
	ids, canProve := ScanBundles([]string{"/Applications", filepath.Join(home, "Applications")})
	a.CLIs = ScanCLIs(cliNames)
	a.Bundles = ids
	a.CanProveAbsence = canProve
	a.Warmed = true
	a.LastRefresh = time.Now()
}

func (a *Apps) RefreshIfNeeded(cliNames []string, maxAge time.Duration) bool {
	// A negative age means the stamp is ahead of the clock: the machine's clock
	// moved backwards, or the stamp came from one that was ahead. Treating that as
	// "young" is the failure this repo keeps repeating -- an unknown age presented
	// as a fresh one. Rescanning is the honest answer, and it restamps with the
	// current clock so the next sample is on solid ground.
	if a != nil && a.Warmed {
		if age := time.Since(a.LastRefresh); age >= 0 && age < maxAge {
			return false
		}
	}
	if a == nil {
		return true
	}
	a.Refresh(cliNames)
	return true
}

func New(cliNames []string) *Apps {
	home, _ := os.UserHomeDir()
	ids, canProve := ScanBundles([]string{"/Applications", filepath.Join(home, "Applications")})
	return &Apps{CLIs: ScanCLIs(cliNames), Bundles: ids, CanProveAbsence: canProve, Warmed: true, LastRefresh: time.Now()}
}

func (apps *Apps) IsInstalled(bundleIDs, processNames []string) *bool {
	if apps == nil || !apps.Warmed {
		return nil
	}
	for _, bundle := range bundleIDs {
		if apps.Bundles[strings.ToLower(bundle)] {
			value := true
			return &value
		}
	}
	for _, name := range processNames {
		if apps.CLIs[strings.ToLower(name)] {
			value := true
			return &value
		}
	}
	if len(bundleIDs) > 0 && !apps.CanProveAbsence {
		return nil
	}
	value := false
	return &value
}

func CLINames(processNames [][]string) []string {
	set := map[string]bool{}
	for _, names := range processNames {
		for _, name := range names {
			set[strings.ToLower(name)] = true
		}
	}
	result := make([]string, 0, len(set))
	for name := range set {
		result = append(result, name)
	}
	sort.Strings(result)
	return result
}

var _ = fmt.Sprintf
