package ledger

import "testing"

// TestReconcileCarriesEveryIntentField is the guard for a real slip: adding a
// field to Intent without copying it in Reconcile leaves the record written but
// unreadable, and every reader silently sees zero. Each field that has a reader
// is listed here, so a new one has to be added in both places or this fails.
func TestReconcileCarriesEveryIntentField(t *testing.T) {
	journal, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	intent := Intent{
		ID: "rec-1", RequestID: "req-1", Attempt: 2, AtMS: 1, Token: "local",
		Model: "m", Upstream: "up", Requested: "asked", Routing: "alias:a",
		Strategy: "order", Tags: []string{"tagged_by:stage"}, Project: "team-p",
		Account: "team-a", GroupID: "quota-group-id", Redacted: map[string]int{"phone": 1},
	}
	if err := journal.WriteIntent(intent); err != nil {
		t.Fatal(err)
	}
	entries, err := journal.Reconcile()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("one record: %+v", entries)
	}
	got := entries[0]
	if got.ID != intent.ID || got.RequestID != intent.RequestID || got.Attempt != intent.Attempt {
		t.Fatalf("identity fields must survive: %+v", got)
	}
	if got.Model != intent.Model || got.Upstream != intent.Upstream || got.Token != intent.Token {
		t.Fatalf("routing fields must survive: %+v", got)
	}
	// Strategy is deliberately absent from Entry: it is forensics-only and no
	// reader groups by it. If that changes, add the field to Entry and to
	// Reconcile, then extend this test.
	if got.Requested != intent.Requested || got.Routing != intent.Routing {
		t.Fatalf("trail fields must survive: %+v", got)
	}
	if got.Project != intent.Project || got.Account != intent.Account || got.GroupID != intent.GroupID {
		t.Fatalf("billing labels must survive: %+v", got)
	}
	if len(got.Tags) != 1 || got.Tags[0] != "tagged_by:stage" {
		t.Fatalf("tags must survive: %+v", got)
	}
}
