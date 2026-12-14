package managedrun

import "testing"

func TestRecoverOnStartupAtEmptyDirs(t *testing.T) {
	out, err := RecoverOnStartupAt(t.TempDir(), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Reclaimed) != 0 || len(out.Unknown) != 0 {
		t.Fatalf("%+v", out)
	}
}
