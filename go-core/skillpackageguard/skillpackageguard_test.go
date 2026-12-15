package skillpackageguard

import "testing"

func node(path string, executable bool, origin Origin) SkillNode {
	return SkillNode{Path: path, Executable: executable, Origin: origin, Bytes: 128}
}

func packageWith(nodes ...SkillNode) *SkillPackage {
	m := map[string]SkillNode{}
	for _, n := range nodes {
		m[n.Path] = n
	}
	return &SkillPackage{Nodes: m}
}

func TestACompletePackageNeedsItsEntryDocument(t *testing.T) {
	good := packageWith(node("SKILL.md", false, OriginBundled), node("scripts/run.sh", true, OriginBundled))
	if r := ValidatePackage(good); r != "" {
		t.Fatalf("a complete package must pass, got %q", r)
	}
	noEntry := packageWith(node("scripts/run.sh", true, OriginBundled))
	if r := ValidatePackage(noEntry); r != RefusalMissingEntry {
		t.Fatalf("missing SKILL.md must be missing_entry, got %q", r)
	}
	if r := ValidatePackage(packageWith()); r != RefusalEmptyPackage {
		t.Fatalf("an empty package must be empty_package, got %q", r)
	}
}

func TestPathsThatEscapeTheRootAreRefused(t *testing.T) {
	for _, path := range []string{"../outside.md", "a/../../b.md", "/etc/passwd", "", "C:\\evil", "a:b"} {
		if !EscapesRoot(path) {
			t.Fatalf("%q must count as escaping", path)
		}
	}
	for _, path := range []string{"SKILL.md", "scripts/run.sh", "docs/guide.md"} {
		if EscapesRoot(path) {
			t.Fatalf("%q must not count as escaping", path)
		}
	}
	escaping := packageWith(node("SKILL.md", false, OriginBundled), node("../evil.sh", true, OriginBundled))
	if r := ValidatePackage(escaping); r != RefusalPathEscapes {
		t.Fatalf("an escaping path must be path_escapes, got %q", r)
	}
}

func TestDocumentsAndResourcesMustNotCarryTheExecutableBit(t *testing.T) {
	bad := packageWith(
		node("SKILL.md", false, OriginBundled),
		node("scripts/run.sh", true, OriginBundled),
		node("docs/guide.md", true, OriginUserAdded),
	)
	if r := ValidatePackage(bad); r != RefusalUnexpectedExecutable {
		t.Fatalf("a .md with x bit must be unexpected_executable, got %q", r)
	}
	// Suffix check is case-insensitive.
	bad2 := packageWith(node("SKILL.md", false, OriginBundled), node("README.MD", true, OriginBundled))
	if r := ValidatePackage(bad2); r != RefusalUnexpectedExecutable {
		t.Fatalf("uppercase .MD must also count, got %q", r)
	}
}

func TestCopyingMustKeepTheExecutableBitAndOrigin(t *testing.T) {
	source := packageWith(node("SKILL.md", false, OriginBundled), node("scripts/run.sh", true, OriginBundled))
	goodTarget := packageWith(node("SKILL.md", false, OriginBundled), node("scripts/run.sh", true, OriginBundled))
	if r := ValidateCopy(PackageCopy{Source: source, Target: goodTarget}); r != "" {
		t.Fatalf("a faithful copy must pass, got %q", r)
	}
	lostBit := packageWith(node("SKILL.md", false, OriginBundled), node("scripts/run.sh", false, OriginBundled))
	if r := ValidateCopy(PackageCopy{Source: source, Target: lostBit}); r != RefusalExecutableLost {
		t.Fatalf("a lost x bit must be executable_lost, got %q", r)
	}
	rewritten := packageWith(node("SKILL.md", false, OriginBundled), node("scripts/run.sh", true, OriginUserAdded))
	if r := ValidateCopy(PackageCopy{Source: source, Target: rewritten}); r != RefusalOriginMismatch {
		t.Fatalf("a rewritten origin must be origin_mismatch, got %q", r)
	}
	// A node missing on the target side is the copy flow's responsibility.
	partial := packageWith(node("SKILL.md", false, OriginBundled))
	if r := ValidateCopy(PackageCopy{Source: source, Target: partial}); r != "" {
		t.Fatalf("a missing target node is out of scope, got %q", r)
	}
}

func TestRefusalOrderAndShape(t *testing.T) {
	// Empty wins over missing entry.
	if r := ValidatePackage(&SkillPackage{}); r != RefusalEmptyPackage {
		t.Fatalf("nil map is an empty package: %q", r)
	}
	// Missing entry is checked before path escapes.
	n := packageWith(node("../evil.sh", true, OriginBundled))
	if r := ValidatePackage(n); r != RefusalMissingEntry {
		t.Fatalf("missing entry is checked first, got %q", r)
	}
}
