package tasks

import "testing"

// SUP-02 的「新确认不漏、同一确认只算一次」：收据记的是「来源 + 事件指纹」。
// 因此两个不同的指纹必须是两件事，各自产生自己的运行；同一个指纹再来是重放，
// 必须一声不响。既有用例只钉了后一半（重放静默），前一半零覆盖——
// 一条「把任何第二次事件都当重放」的实现会让全部既有用例照样通过。

func confirmedObservation(t *testing.T, base SourceObservation, fingerprint string, status string) SourceObservation {
	t.Helper()
	value := base
	value.Source = base.Source
	value.Fingerprint = observationHash(fingerprint)
	value.Status = status
	return value
}

func TestProjectObservationsKeepsTwoIndependentConfirmations(t *testing.T) {
	store, data, source, choice := observationFixture(t)
	base := choice.Observation
	base.Kind = nil
	base.Artifact = readableArtifact(t)

	first := confirmedObservation(t, base, "confirmation-one", "ready")
	one, err := store.ProjectObservations([]SourceObservation{first}, 3)
	if err != nil || one == nil {
		t.Fatalf("the first confirmation must land: %+v %v", one, err)
	}
	if len(one.Runs) != 1 || len(one.EventReceipts) != 1 {
		t.Fatalf("one confirmation is one run and one receipt: %+v %+v", one.Runs, one.EventReceipts)
	}
	firstRun := one.Runs[0].ID

	// A second confirmation with a different fingerprint is a second event, not a
	// replay. It has to start its own run on the same task.
	second := confirmedObservation(t, base, "confirmation-two", "ready")
	two, err := store.ProjectObservations([]SourceObservation{second}, 4)
	if err != nil || two == nil {
		t.Fatalf("the second confirmation must land: %+v %v", two, err)
	}
	if len(two.Runs) != 2 {
		t.Fatalf("two independent confirmations must be two runs, got %d", len(two.Runs))
	}
	if len(two.EventReceipts) != 2 {
		t.Fatalf("each confirmation keeps its own receipt, got %d", len(two.EventReceipts))
	}
	for _, receipt := range two.EventReceipts {
		if !sameSource(receipt.Source, source) {
			t.Fatalf("receipts must name the bound source: %+v", receipt)
		}
	}
	if two.EventReceipts[0].Fingerprint == two.EventReceipts[1].Fingerprint {
		t.Fatalf("the two receipts must differ: %+v", two.EventReceipts)
	}
	if two.Runs[1].TaskID != data.Tasks[0].ID || two.Runs[1].Status != "ready" {
		t.Fatalf("the second run belongs to the bound task: %+v", two.Runs[1])
	}
	if two.Runs[1].ID == firstRun {
		t.Fatalf("the second confirmation reused the first run")
	}
	// The first run is finished and the task moved on: its receipt still points at it,
	// so history is not rewritten when the next event arrives.
	if two.EventReceipts[0].RunID != firstRun {
		t.Fatalf("the first receipt must keep pointing at the first run: %+v", two.EventReceipts[0])
	}
	if *two.Tasks[0].CurrentRunID != two.Runs[1].ID {
		t.Fatalf("the task must follow the newest run: %+v", two.Tasks[0])
	}

	// Replaying either confirmation is silent and changes nothing.
	before := readDocument(t, store.Path)
	for _, replay := range []SourceObservation{first, second} {
		if got, err := store.ProjectObservations([]SourceObservation{replay}, 5); err != nil || got != nil {
			t.Fatalf("a replayed confirmation must not write: %+v %v", got, err)
		}
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("replays changed the document:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
}

// 收据的键是「来源 + 指纹」，两样都要核对。只比指纹的实现会出这种事：
// 两个任务分别绑在 codex 与 claude 会话上，各自收到自己那条确认，
// 两条确认的指纹恰好一样（指纹是内容哈希，不保证跨会话唯一），
// 于是第二个任务的确认被当成第一个的重放吞掉，它永远等不到那次确认。
func TestProjectObservationsDoesNotMistakeAnotherSourceForAReplay(t *testing.T) {
	store, _, _, choice := observationFixture(t)
	bound, err := (Store{Path: store.Path}).Load()
	if err != nil {
		t.Fatal(err)
	}

	// 第二个任务绑在另一个会话上。
	created, err := store.Create("另一个任务", nil, bound.Revision, 2)
	if err != nil {
		t.Fatal(err)
	}
	claudeSource := Source{AgentID: "claude", SessionID: observationHash("claude-session")}
	linked, err := store.Link(created.Tasks[1].ID, claudeSource, created.Revision, 3)
	if err != nil {
		t.Fatalf("link the second source: %v", err)
	}

	artifact := readableArtifact(t)
	codexEvent := SourceObservation{Source: choice.Source, Fingerprint: observationHash("the-same-content"), Status: "ready", Artifact: artifact}
	claudeEvent := SourceObservation{Source: claudeSource, Fingerprint: observationHash("the-same-content"), Status: "ready", Artifact: artifact}

	if got, err := store.ProjectObservations([]SourceObservation{codexEvent}, 4); err != nil || got == nil {
		t.Fatalf("the codex confirmation must land: %+v %v", got, err)
	}
	// 同指纹、不同来源：这是另一件事，必须各自落地。
	two, err := store.ProjectObservations([]SourceObservation{claudeEvent}, 5)
	if err != nil || two == nil {
		t.Fatalf("a confirmation from another bound source must land too: %+v %v", two, err)
	}
	if len(two.EventReceipts) != 2 {
		t.Fatalf("two sources mean two receipts even with one fingerprint, got %d", len(two.EventReceipts))
	}
	if two.EventReceipts[0].Fingerprint != two.EventReceipts[1].Fingerprint {
		t.Fatalf("the fixture did not actually repeat the fingerprint: %+v", two.EventReceipts)
	}
	if sameSource(two.EventReceipts[0].Source, two.EventReceipts[1].Source) {
		t.Fatalf("the two receipts must name different sources: %+v", two.EventReceipts)
	}
	if len(two.Runs) != 2 {
		t.Fatalf("each task gets its own run, got %d", len(two.Runs))
	}

	// 同一来源把同一个指纹再来一遍，那才是重放。
	before := readDocument(t, store.Path)
	if got, err := store.ProjectObservations([]SourceObservation{codexEvent, claudeEvent}, 6); err != nil || got != nil {
		t.Fatalf("both are replays of their own source: %+v %v", got, err)
	}
	if after := readDocument(t, store.Path); after != before {
		t.Fatalf("replays changed the document:\n--- before ---\n%s\n--- after ---\n%s", before, after)
	}
	_ = linked
}
