package plan

import "testing"

// Physical identity must fail closed when this build cannot supply device and
// inode: two zero-valued identities would otherwise compare equal, so a same-path
// replacement would look like the captured file. This file carries no build tag
// on purpose — the platforms that take the not-yet-implemented branch are exactly
// where this assertion needs evidence.
func TestUnverifiableFileIdentityIsRefusedNotCompared(t *testing.T) {
	if (fileIdentity{createdSec: 1}).verifiable() {
		t.Fatal("an all-zero identity claimed to be verifiable")
	}
	namespace := []fileIdentity{{createdSec: 1}}
	if (sourceIdentity{pathHash: "h", namespace: namespace, file: fileIdentity{createdSec: 1}}).verifiable() {
		t.Fatal("a source with zero file identity claimed to be verifiable")
	}
	verified := sourceIdentity{pathHash: "h", namespace: []fileIdentity{{device: 1, inode: 1, createdSec: 1}}, file: fileIdentity{device: 1, inode: 1, createdSec: 1}}
	if !verified.verifiable() {
		t.Fatal("a fully identified source was refused")
	}
}
