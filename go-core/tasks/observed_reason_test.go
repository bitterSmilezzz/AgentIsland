package tasks

import (
	"errors"
	"testing"
)

// SUP-02 的「过期与未知各自独立表达」：这两种情况在界面上是两种处置——
// 「从未观测过」是本构建没接观测能力，用户无从刷新；「来源已变化」是会话换了，
// 刷新来源列表就能恢复。把它们并成同一个错误，界面只能一律说「请刷新」。
//
// 既有用例只断言 err != nil，所以把未观测也说成过期时它照样通过（已实测）。
//
// 注意：ObservedSources 内含 sync.RWMutex，不能赋值或返回副本（go vet 会拒），
// 所以下面每处样本都用独立变量。
func TestObservedSourcesSeparatesUnavailableFromExpired(t *testing.T) {
	var unpublished ObservedSources
	if _, err := unpublished.List(); !errors.Is(err, ErrObservationsUnavailable) {
		t.Fatalf("an unpublished store is unavailable, not a stale source: %v", err)
	}
	// Publish(nil) 是「观测到了，这一轮没有来源」：那是空样本，不是不可用。
	unpublished.Publish(nil)
	if listed, err := unpublished.List(); err != nil || len(listed) != 0 {
		t.Fatalf("an empty sample must stay readable: %+v %v", listed, err)
	}

	profile := codexProfile(t)
	path := "/fixture/rollout-019c6e27-e55b-73d1-87d8-4e01f1f75043.jsonl"
	choice, ok := ObserveSession(profile, path, "", nil, SessionSignal{Kind: "completed", Fingerprint: "one"})
	if !ok {
		t.Fatal("observation refused")
	}
	var published ObservedSources
	published.Publish([]ObservedChoice{choice})

	// 已发布样本里没有这个来源：来源变了，不是没接观测。
	retired := choice.Source
	retired.SessionID = observationHash("a-session-that-was-replaced")
	if _, err := published.Target(retired); !errors.Is(err, ErrSourceExpired) {
		t.Fatalf("a replaced session is expired, got %v", err)
	}
	// LinkSource 目前返回的是带 code 的 Error 结构，不是这个导出值——
	// 调用方只能按文案或 code 判定。本轮只钉与 Target 一致的语义：
	// 它必须报「过期」这一类，而不是「尚未观测」那一类。
	linkExpired := func(err error) bool {
		var structured Error
		return errors.As(err, &structured) && structured.Code == "source_expired"
	}
	if _, err := published.LinkSource(retired.AgentID, retired.SessionID); !linkExpired(err) {
		t.Fatalf("linking a replaced session must report a stale source, got %v", err)
	}
	if _, err := published.LinkSource("claude", choice.Source.SessionID); !linkExpired(err) {
		t.Fatalf("linking a never-observed agent must report a stale source, got %v", err)
	}

	// 空样本下的过期判断同上：观测在跑，只是当前没有来源。
	var emptied ObservedSources
	emptied.Publish(nil)
	if _, err := emptied.Target(choice.Source); !errors.Is(err, ErrSourceExpired) {
		t.Fatalf("an empty sample still knows the source is gone: %v", err)
	}

	// 而完全没发布过的存储：不可用，不是过期。
	var never ObservedSources
	if _, err := never.Target(choice.Source); !errors.Is(err, ErrObservationsUnavailable) {
		t.Fatalf("an unpublished store is unavailable: %v", err)
	}
}
