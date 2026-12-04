// Package sqlitedsn builds SQLite "file:" URIs that both SQLite and
// modernc.org/sqlite accept on every supported platform.
package sqlitedsn

import (
	"errors"
	"net/url"
	"path/filepath"
	"strings"
)

// ErrUnsupportedPath reports a path this package refuses to turn into a DSN
// rather than emitting one that only fails later inside the SQL driver.
var ErrUnsupportedPath = errors.New("sqlitedsn: unsupported path")

// File returns the DSN for path. query is the raw URI query without the
// leading '?' ("mode=ro&_pragma=busy_timeout(1000)").
//
// A Windows drive path is rewritten to a URI path ("/C:/dir/file.db").
// Assembling url.URL{Path: `C:\dir\file.db`} on Windows makes net/url read
// "C:" as the authority, so String() yields "file://C:%5Cdir%5Cfile.db" and
// SQLite refuses it with "invalid uri authority". The rewrite is a plain
// string operation on purpose: it must be unit-testable on a POSIX host,
// where filepath.ToSlash is a no-op and the bug cannot be reproduced.
//
// Errors come back from toURIPath only: accepting a path it cannot express
// would defer the failure to the SQL layer, where the cause is unreadable.
func File(path, query string) (string, error) {
	uriPath, err := toURIPath(path)
	if err != nil {
		return "", err
	}
	uri := url.URL{Scheme: "file", Path: uriPath, RawQuery: query}
	return uri.String(), nil
}

// toURIPath decides the shape from the path it was given, then rewrites a
// drive prefix. Order matters in both directions: rewriting before Abs would
// lose a bare-drive name ("C:x.sqlite"), and absolutising before the drive
// check would let a POSIX host glue `C:\...` onto its working directory
// instead of recognising it as a drive path.
func toURIPath(path string) (string, error) {
	if hasNetworkPrefix(path) {
		return "", ErrUnsupportedPath
	}
	// On a POSIX host Abs treats `C:\dir\file.db` as relative and glues it
	// onto the working directory, so the drive check has to run first and the
	// Windows branch completes the absolute form itself.
	if hasDrivePrefix(path) {
		// Abs only fills in a missing directory part ("C:x.sqlite"); a fully
		// qualified drive path is already absolute.
		if absolute, err := filepath.Abs(path); err == nil && hasDrivePrefix(absolute) {
			path = absolute
		}
		return "/" + path[:1] + ":" + strings.ReplaceAll(path[2:], `\`, "/"), nil
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if hasDrivePrefix(absolute) {
		// A relative name became absolute on Windows ("db/x.sqlite" ->
		// `C:\dir\db\x.sqlite`). This branch is unreachable on a POSIX host.
		return "/" + absolute[:1] + ":" + strings.ReplaceAll(absolute[2:], `\`, "/"), nil
	}
	return absolute, nil
}

// hasDrivePrefix reports a "C:\..." or "C:/..." path without touching
// other platforms' behaviour: a POSIX filename may legally contain ':' and
// backslashes, and rewriting it would corrupt the path.
func hasDrivePrefix(path string) bool {
	if len(path) < 3 || path[1] != ':' {
		return false
	}
	c := path[0]
	if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return false
	}
	return path[2] == '\\' || path[2] == '/'
}

// hasNetworkPrefix reports a UNC path (\\server\share) or a device path.
// A file: DSN cannot address either, so the caller must see the refusal
// instead of a DSN that fails inside SQLite.
func hasNetworkPrefix(path string) bool {
	if strings.HasPrefix(path, `\\`) {
		return true
	}
	// Device syntax (\\?\ and \\.\) also starts with a double backslash.
	return false
}
