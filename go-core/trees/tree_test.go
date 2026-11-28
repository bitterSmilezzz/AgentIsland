package trees

import "testing"

func cpu(value float64) *float64 { return &value }

func TestBuildHandlesCycleAndDuplicate(t *testing.T) {
	table := []Hit{
		{PID: 2, PPID: 1, Name: "a", Memory: 1024 * 1024, CPU: cpu(1)},
		{PID: 3, PPID: 2, Name: "b", Memory: 2 * 1024 * 1024},
		{PID: 1, PPID: 3, Name: "root"},
		{PID: 4, PPID: 1, Name: "c", CPU: cpu(0.01)},
	}
	report := Build(1, table)
	if report.SubprocessCount != 3 || report.CPUMeasuredCount != 2 || report.TotalSubprocessMemory != 3*1024*1024 {
		t.Fatalf("totals: %+v", report)
	}
	if len(report.Nodes) != 2 || len(report.Nodes[0].Children) != 1 {
		t.Fatalf("tree: %+v", report.Nodes)
	}
	if report.TotalCPUText != "1.0%" || report.Nodes[1].CPUText != "0%" {
		t.Fatalf("texts: %s %s", report.TotalCPUText, report.Nodes[1].CPUText)
	}
}

func TestEmptyRootAndUnmeasured(t *testing.T) {
	empty := Build(0, []Hit{{PID: 2, PPID: 1, CPU: cpu(3)}})
	if len(empty.Nodes) != 0 || empty.TotalSubprocessCPU != nil || empty.TotalCPUText != "—（本拍无差分窗口）" {
		t.Fatalf("empty: %+v", empty)
	}
	report := Build(1, []Hit{{PID: 2, PPID: 1, Memory: 512 * 1024}})
	if report.TotalSubprocessCPU != nil || report.TotalMemoryText != "<1M" {
		t.Fatalf("unmeasured: %+v", report)
	}
}
