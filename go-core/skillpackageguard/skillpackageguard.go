// Package skillpackageguard holds the integrity and copy-safety judgements for
// skill packages. Ported from
// archive/rust-final-2026-11-29:app/src-tauri/src/skill_package_guard.rs.
//
// A skill package is a bounded, descriptor-relative tree that records each
// node's executable bit. This package adds the cross-device copy semantics:
// what must be preserved, and what must be re-examined.
//
// Pure functions only: no filesystem.
package skillpackageguard

import (
	"sort"
	"strings"
)

// Origin is where a node came from.
type Origin string

const (
	OriginBundled   Origin = "bundled"
	OriginUserAdded Origin = "user_added"
)

// SkillNode is one node of a skill package.
type SkillNode struct {
	Path       string
	Executable bool
	Origin     Origin
	Bytes      int
}

// PackageRefusal is a fixed refusal code (empty string means accepted).
type PackageRefusal string

const (
	RefusalMissingEntry         PackageRefusal = "missing_entry"
	RefusalPathEscapes          PackageRefusal = "path_escapes"
	RefusalUnexpectedExecutable PackageRefusal = "unexpected_executable"
	RefusalExecutableLost       PackageRefusal = "executable_lost"
	RefusalOriginMismatch       PackageRefusal = "origin_mismatch"
	RefusalEmptyPackage         PackageRefusal = "empty_package"
)

// SkillPackage is a set of nodes keyed by relative path.
type SkillPackage struct {
	Nodes map[string]SkillNode
}

// PackageCopy compares a source package with the package copied to a target machine.
type PackageCopy struct {
	Source *SkillPackage
	Target *SkillPackage
}

func sortedPaths(p *SkillPackage) []string {
	paths := make([]string, 0, len(p.Nodes))
	for path := range p.Nodes {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

// ValidatePackage validates the basic shape: non-empty, contains SKILL.md,
// paths do not escape the root, and documents/resources carry no executable bit.
func ValidatePackage(packageNode *SkillPackage) PackageRefusal {
	if len(packageNode.Nodes) == 0 {
		return RefusalEmptyPackage
	}
	if _, ok := packageNode.Nodes["SKILL.md"]; !ok {
		return RefusalMissingEntry
	}
	for _, path := range sortedPaths(packageNode) {
		node := packageNode.Nodes[path]
		if EscapesRoot(node.Path) {
			return RefusalPathEscapes
		}
		// Only scripts should carry the executable bit; a document or resource with
		// x is an attack surface.
		if node.Executable && isEntryOrResource(node.Path) {
			return RefusalUnexpectedExecutable
		}
	}
	return ""
}

// ValidateCopy checks that a copy to another machine kept the executable bit
// and the origin of each source node.
func ValidateCopy(copy PackageCopy) PackageRefusal {
	for _, path := range sortedPaths(copy.Source) {
		source := copy.Source.Nodes[path]
		target, ok := copy.Target.Nodes[path]
		if !ok {
			continue // a missing node is the copy flow's responsibility, not this judgement
		}
		if source.Executable && !target.Executable {
			return RefusalExecutableLost
		}
		if source.Origin != target.Origin {
			return RefusalOriginMismatch
		}
	}
	return ""
}

// EscapesRoot reports whether a skill-relative path escapes the skill root.
func EscapesRoot(path string) bool {
	if path == "" {
		return true
	}
	if strings.HasPrefix(path, "/") || strings.Contains(path, ":") {
		return true
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return true
		}
	}
	return false
}

func isEntryOrResource(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".txt") ||
		strings.HasSuffix(lower, ".json") || strings.HasSuffix(lower, ".yaml") ||
		strings.HasSuffix(lower, ".yml")
}
