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
	// LinkSource 与 Target 说的是同一件事，所以判定也该是同一个谓词。
	// BUG-073 修的就是这里：它原先返回结构化 Error 却不带 sentinel，按
	// errors.Is 写的调用方会静默漏掉这条。
	if _, err := published.LinkSource(retired.AgentID, retired.SessionID); !errors.Is(err, ErrSourceExpired) {
		t.Fatalf("linking a replaced session must report ErrSourceExpired, got %v", err)
	}
	if _, err := published.LinkSource("claude", choice.Source.SessionID); !errors.Is(err, ErrSourceExpired) {
		t.Fatalf("linking a never-observed agent must report ErrSourceExpired, got %v", err)
	}
	// 结构化那一层仍要在：界面按 code 分类，不能只剩一个 sentinel。
	if _, err := published.LinkSource(retired.AgentID, retired.SessionID); err == nil {
		t.Fatal("a replaced session must still be refused")
	} else {
		var structured Error
		if !errors.As(err, &structured) || structured.Code != "source_expired" {
			t.Fatalf("the refusal must keep its code for the UI: %+v", structured)
		}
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
