package main

import "testing"

func TestSampleCPURejectsPIDReuse(t *testing.T) {
	mark := sampleMark{start: 100, cpu: 500}
	sample := processSample{start: 100, cpuNs: 1_000_000_500}
	value, valid := sampleCPU(mark, sample, 1, 1)
	if !valid || value < 99.9 || value > 100.1 {
		t.Fatalf("delta: %v %v", value, valid)
	}
	reused := processSample{start: 200, cpuNs: 1_000_000_500}
	if _, valid := sampleCPU(mark, reused, 1, 1); valid {
		t.Fatal("PID reuse must not produce a delta")
	}
	if _, valid := sampleCPU(sampleMark{}, sample, 1, 1); valid {
		t.Fatal("first sample must not produce a delta")
	}
}
