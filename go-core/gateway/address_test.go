package gateway

import "testing"

// TestAddressPrefixDoesNotAdmitANeighbour pins the specific accident the trailing
// dot exists to prevent: an entry of 10.0.0.1 must not admit 10.0.0.10.
//
// This is the case a plain strings.HasPrefix gets wrong, and it is why the range
// form requires a trailing dot instead of accepting a bare prefix.
func TestAddressPrefixDoesNotAdmitANeighbour(t *testing.T) {
	if addressAllowed([]string{"10.0.0.1"}, "10.0.0.10:443") {
		t.Fatal("10.0.0.1 must not admit 10.0.0.10")
	}
	if !addressAllowed([]string{"10.0.0."}, "10.0.0.10:443") {
		t.Fatal("the trailing-dot range must admit its members")
	}
	if addressAllowed([]string{"10.0.0."}, "10.0.1.10:443") {
		t.Fatal("the range must not cross an octet boundary")
	}
}
