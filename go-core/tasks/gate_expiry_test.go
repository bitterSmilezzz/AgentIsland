package tasks

import "testing"

// SUP-02 的最后一条待验：旧运行上没处理的事项，在新事件到来时必须作废。
//
// 实测把这条判据的边界划清了。观测路径上「新运行开始时作废旧关口」那段
// （recordProgress 的 startNew 分支）**到不了**：能开新运行的观测事件是
// ready（旧运行已结束），而 ready 事件的 observationTitle 要求 Kind 为空、
// 因此不挂关口；能挂关口的 waiting 事件又不算 finished，不开新运行。
// 那一段只有一个真实入口：人工 recordProgress（看板拖拽改状态、人工受理），
// 它的 kind 可非空、状态可非 finished。
//
// 2026-12-10 实测：连人工路径也构造不出「旧运行已 finished 且仍挂着 open 关口」这个
// 前提——每次 recordProgress 进来都先按 runID 把 open 关口置 expired，所以那个形状
// 一到手就已经被第二段抹平了。也就是说 startNew 分支里那段作废是**重叠防线**，
// 不可单独观测，不为一处专门造夹具。本条只钉真正可达的那半：同一条运行里
// 再来一个关口时，先前那个必须作废。
//
// 此前零覆盖：既有断层用例只从 ready 开新运行，那一步旧运行上没有打开的事项可作废。
// 不作废的后果是具体的：界面上同时挂两个「待处理」，用户处理完新的再去点旧的，
// 那个事项指向的是一次已经结束的运行。

func readTaskDocument(t *testing.T, path string) Data {
	t.Helper()
	data, err := (Store{Path: path}).Load()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func openOneGate(t *testing.T, store WriteStore, event SourceObservation) *Data {
	t.Helper()
	write, err := store.ProjectObservations([]SourceObservation{event}, 3)
	if err != nil || write == nil {
		t.Fatalf("the first gate must land: %+v %v", write, err)
	}
	if len(write.Attentions) != 1 || write.Attentions[0].State != "open" {
		t.Fatalf("the fixture needs exactly one open gate: %+v", write.Attentions)
	}
	return write
}

// 同一运行里又来一个关口：不换运行，但先前那个必须作废。
// 走的是 recordProgress 里「不换 runID」的那段，这是观测路径上唯一可达的作废点。
func TestASecondGateOnTheSameRunExpiresTheFirst(t *testing.T) {
	store, _, _, choice := observationFixture(t)
	base := choice.Observation

	question := base
	question.Status = "waiting"
	kind := "answer"
	question.Kind = &kind
	// 关口的正文引用必须与它的种类一致，否则 observationTitle 直接拒收。
	question.Artifact = &ArtifactEvidence{EventRef: observationHash("the-first-question"), Kind: kind}
	question.Fingerprint = observationHash("the-first-question")
	first := openOneGate(t, store, question)
	runID := first.Attentions[0].RunID

	// 第二个关口落在同一条运行上：状态仍是 waiting，所以不换运行。
	again := question
	again.Fingerprint = observationHash("the-second-question")
	again.Artifact = &ArtifactEvidence{EventRef: observationHash("the-second-question"), Kind: kind}
	after, err := store.ProjectObservations([]SourceObservation{again}, 4)
	if err != nil || after == nil {
		t.Fatalf("the second gate must land: %+v %v", after, err)
	}
	if len(after.Runs) != 1 {
		t.Fatalf("a waiting event does not start a new run, got %d runs", len(after.Runs))
	}
	active := 0
	for _, gate := range after.Attentions {
		if gate.RunID == runID && gate.State == "open" {
			active++
		}
	}
	if active != 1 {
		t.Fatalf("the previous gate on this run must expire, %d still open: %+v", active, after.Attentions)
	}
	// 作废必须落到盘上，不能只在内存里改过。
	stored := readTaskDocument(t, store.Path)
	onDisk := 0
	for _, gate := range stored.Attentions {
		if gate.State == "open" {
			onDisk++
		}
	}
	if onDisk != 1 {
		t.Fatalf("exactly one gate may stay open on disk, got %d: %+v", onDisk, stored.Attentions)
	}
	// 旧的确实变成了 expired，而不是被删掉：历史要留着。
	expired := 0
	for _, gate := range stored.Attentions {
		if gate.State == "expired" {
			expired++
		}
	}
	if expired != 1 {
		t.Fatalf("the previous gate must be kept and marked expired, got %d: %+v", expired, stored.Attentions)
	}
}
