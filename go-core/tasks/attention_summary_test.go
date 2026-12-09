package tasks

import "testing"

// SUP-03 的「统计不重复」：待处理概览计的是**运行**，不是行、也不是任务。
// 同一次运行上挂多个打开的事项只算一次；几个任务指向同一次运行也只算一次；
// 指向别人运行的那条不并入；已关闭的事项不再代表那次运行。
// 人与失败的划分跟着被选中的那条事项走：运行失败但仍有打开事项时，等人回话就是人的事。
//
// 这条判据此前零覆盖：既有汇总用例与金标准 attention.json 里每条运行恰好挂一个
// 打开事项，于是去重键、归属核对、多事项择一与 Failure 位都没有被执行过。

func addCountedRun(t *testing.T, data *Data, name, status string, updated int64) {
	t.Helper()
	data.Tasks = append(data.Tasks, Task{
		ID: name + "-task", Title: name, CurrentRunID: strPtr(name + "-run"),
		CreatedMS: updated, UpdatedMS: updated, Revision: 1,
	})
	data.Runs = append(data.Runs, Run{
		ID: name + "-run", TaskID: name + "-task", Status: status,
		StartedMS: updated, Revision: 1,
	})
}

func addGate(data *Data, id, runID, kind, state string) {
	data.Attentions = append(data.Attentions, Attention{
		ID: id, RunID: runID, Kind: kind, State: state,
	})
}

func TestAttentionSummaryCountsOneRunOnce(t *testing.T) {
	// 1) 同一次运行上两个打开事项：运行只算一次，且第一个要取更急的那条。
	//    事项顺序故意把较缓的排前面，好让「取更急」与「按顺序取第一条」分开。
	t.Run("one run with two open attentions counts once", func(t *testing.T) {
		data := Default()
		addCountedRun(t, &data, "dup", "ready", 10)
		addGate(&data, "dup-review", "dup-run", "result_review", "open")
		addGate(&data, "dup-answer", "dup-run", "answer", "open")
		summary := Summarize(data)
		if summary.Total != 1 {
			t.Fatalf("one run must count once, got total %d", summary.Total)
		}
		if summary.First == nil || summary.First.AttentionID == nil || *summary.First.AttentionID != "dup-answer" {
			t.Fatalf("the more urgent gate must speak for the run, got %+v", summary.First)
		}
		if summary.First.Label != "待回答" {
			t.Fatalf("the label must follow the chosen gate, got %q", summary.First.Label)
		}
	})

	// 2) 同一优先级的两个事项：按 id 取小的那个，不能按出现顺序。
	t.Run("equal priority is settled by the smaller id", func(t *testing.T) {
		data := Default()
		addCountedRun(t, &data, "tie", "ready", 10)
		addGate(&data, "tie-z", "tie-run", "confirmation", "open")
		addGate(&data, "tie-a", "tie-run", "confirmation", "open")
		summary := Summarize(data)
		if summary.Total != 1 {
			t.Fatalf("one run must count once, got total %d", summary.Total)
		}
		if summary.First == nil || summary.First.AttentionID == nil || *summary.First.AttentionID != "tie-a" {
			t.Fatalf("the smaller id must be picked on equal priority, got %+v", summary.First)
		}
	})

	// 3) 已关闭的事项不再占位：既不成为那条运行的代表，也不让运行继续挂在那里。
	t.Run("a closed attention holds no place", func(t *testing.T) {
		data := Default()
		addCountedRun(t, &data, "closed", "ready", 10)
		addGate(&data, "closed-old", "closed-run", "answer", "closed")
		if summary := Summarize(data); summary.Total != 0 {
			t.Fatalf("a run with only closed attentions must not be counted, got total %d", summary.Total)
		}
		addGate(&data, "closed-new", "closed-run", "answer", "open")
		summary := Summarize(data)
		if summary.Total != 1 {
			t.Fatalf("the open one must still count, got total %d", summary.Total)
		}
		if summary.First == nil || summary.First.AttentionID == nil || *summary.First.AttentionID != "closed-new" {
			t.Fatalf("the closed attention must not represent the run, got %+v", summary.First)
		}
	})

	// 4) 两个任务指向同一次运行：只算一次，而且归给真正拥有那条运行的任务。
	t.Run("two tasks pointing at one run count once", func(t *testing.T) {
		data := Default()
		data.Tasks = append(data.Tasks,
			Task{ID: "owner-task", Title: "owner", CurrentRunID: strPtr("shared-run"), CreatedMS: 1, UpdatedMS: 5, Revision: 1},
			Task{ID: "other-task", Title: "other", CurrentRunID: strPtr("shared-run"), CreatedMS: 1, UpdatedMS: 9, Revision: 1},
		)
		data.Runs = append(data.Runs, Run{ID: "shared-run", TaskID: "owner-task", Status: "waiting", StartedMS: 1, Revision: 1})
		addGate(&data, "shared-gate", "shared-run", "answer", "open")
		summary := Summarize(data)
		if summary.Total != 1 {
			t.Fatalf("one run must count once even when two tasks point at it, got total %d", summary.Total)
		}
		if summary.First == nil || summary.First.TaskID != "owner-task" {
			t.Fatalf("the run must stay with the task that owns it, got %+v", summary.First)
		}
		if summary.HumanCount != 1 || summary.FailedCount != 0 {
			t.Fatalf("counts must follow the single counted run: %+v", summary)
		}
	})

	// 5) 任务指向一条属于别人的运行：不并进来，也不算到本任务头上。
	t.Run("a run owned by another task is not merged", func(t *testing.T) {
		data := Default()
		data.Tasks = append(data.Tasks,
			Task{ID: "owner-task", Title: "owner", CreatedMS: 1, UpdatedMS: 1, Revision: 1},
			Task{ID: "host-task", Title: "host", CurrentRunID: strPtr("owner-run"), CreatedMS: 1, UpdatedMS: 9, Revision: 1},
		)
		data.Runs = append(data.Runs, Run{ID: "owner-run", TaskID: "owner-task", Status: "failed", StartedMS: 1, Revision: 1})
		if summary := Summarize(data); summary.Total != 0 {
			t.Fatalf("a run owned by another task must not be merged, got total %d", summary.Total)
		}
	})

	// 6) 运行已失败但仍有打开事项：等人回话算人的事，不算执行失败。
	//    归档任务的那条事项不能越位代表本运行（它连自己的运行都不该被算进来）。
	t.Run("a failed run with an open gate stays a human item", func(t *testing.T) {
		data := Default()
		data.Tasks = append(data.Tasks,
			Task{ID: "host-task", Title: "host", CurrentRunID: strPtr("host-run"), CreatedMS: 1, UpdatedMS: 9, Revision: 1},
			Task{ID: "gone-task", Title: "gone", CurrentRunID: strPtr("gone-run"), CreatedMS: 1, UpdatedMS: 1, Revision: 1, ArchivedMS: int64Ptr(2)},
		)
		data.Runs = append(data.Runs,
			Run{ID: "host-run", TaskID: "host-task", Status: "failed", StartedMS: 1, Revision: 1},
			Run{ID: "gone-run", TaskID: "gone-task", Status: "ready", StartedMS: 1, Revision: 1},
		)
		// 外来那条故意更急（answer 比 result_review 靠前）且 id 更小：
		// 一旦不核对 RunID，它会冒名占掉本运行的位子。
		addGate(&data, "host-gate", "host-run", "result_review", "open")
		addGate(&data, "aaa-gone", "gone-run", "answer", "open")
		summary := Summarize(data)
		if summary.Total != 1 || summary.HumanCount != 1 || summary.FailedCount != 0 {
			t.Fatalf("an open gate outranks the failure flag and an archived task holds nothing: %+v", summary)
		}
		if summary.First == nil || summary.First.Failure {
			t.Fatalf("a run asking a human is not an execution failure, got %+v", summary.First)
		}
		if summary.First.AttentionID == nil || *summary.First.AttentionID != "host-gate" {
			t.Fatalf("another run's attention must not represent this run, got %+v", summary.First)
		}
	})

	// 7) 没有打开事项的运行：等人与失败各自成档，两者不互相顶替。
	t.Run("a run with no gate is labelled by its status", func(t *testing.T) {
		data := Default()
		addCountedRun(t, &data, "waiting", "waiting", 10)
		addCountedRun(t, &data, "failed", "failed", 20)
		summary := Summarize(data)
		if summary.Total != 2 || summary.HumanCount != 1 || summary.FailedCount != 1 {
			t.Fatalf("one waiting plus one failed: %+v", summary)
		}
		if summary.First == nil || summary.First.Label != "等待处理" || summary.First.Failure {
			t.Fatalf("waiting outranks failure and is its own label, got %+v", summary.First)
		}
		data.Tasks[1].ArchivedMS = int64Ptr(99)
		if next := Summarize(data); next.Total != 1 || next.FailedCount != 0 {
			t.Fatalf("an archived task must leave the failure count too: %+v", next)
		}
	})

	// 8) 同一优先级下先看更新时间：最近动的排前，不能按声明顺序。
	//    两条的 id 顺序故意与时间顺序相反，好让「按时间」和「按 id」分开。
	t.Run("the freshest run wins inside one priority", func(t *testing.T) {
		data := Default()
		addCountedRun(t, &data, "aaa", "waiting", 10)
		addCountedRun(t, &data, "zzz", "waiting", 30)
		summary := Summarize(data)
		if summary.Total != 2 {
			t.Fatalf("two independent waiting runs: %+v", summary)
		}
		if summary.First == nil || summary.First.TaskID != "zzz-task" {
			t.Fatalf("the freshest waiting run must lead, got %+v", summary.First)
		}
	})

	// 9) 时间也相同时按任务 id 排：否则同一份文档每次读出来顺序都可能不同。
	t.Run("equal priority and time is settled by the task id", func(t *testing.T) {
		data := Default()
		addCountedRun(t, &data, "bbb", "waiting", 30)
		addCountedRun(t, &data, "aaa", "waiting", 30)
		summary := Summarize(data)
		if summary.First == nil || summary.First.TaskID != "aaa-task" {
			t.Fatalf("the smaller task id must lead when nothing else separates them, got %+v", summary.First)
		}
	})

	// 10) 畸形数据：两个任务写着同一个 id、指向同一次运行。
	//     这正是 format 上游失手时的形状，运行不能被算两遍。
	t.Run("malformed duplicates still count one run once", func(t *testing.T) {
		data := Default()
		data.Tasks = append(data.Tasks,
			Task{ID: "same-task", Title: "first", CurrentRunID: strPtr("same-run"), CreatedMS: 1, UpdatedMS: 1, Revision: 1},
			Task{ID: "same-task", Title: "second", CurrentRunID: strPtr("same-run"), CreatedMS: 1, UpdatedMS: 9, Revision: 1},
		)
		data.Runs = append(data.Runs, Run{ID: "same-run", TaskID: "same-task", Status: "waiting", StartedMS: 1, Revision: 1})
		if summary := Summarize(data); summary.Total != 1 {
			t.Fatalf("one run must count once even when two task rows claim it, got total %d", summary.Total)
		}
	})
}
