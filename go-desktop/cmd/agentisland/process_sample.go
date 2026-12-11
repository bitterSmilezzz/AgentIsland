package main

type sampleMark struct {
	start uint64
	cpu   uint64
}

type processSample struct {
	pid    int
	ppid   uint32
	start  uint64
	name   string
	path   string
	cpuNs  uint64
	memory uint64
	// zombie is the kernel's SZOMB state: the process has exited and its parent
	// has not collected it yet. It is not a judgement this build makes -- it is
	// read from pbi_status, because a zombie holds no work and must never look
	// alive to a cleanup tool.
	zombie bool
}

func sampleCPU(previous sampleMark, sample processSample, delta float64, cpuCount float64) (float64, bool) {
	if previous.start == 0 || previous.start != sample.start || delta <= 0 || cpuCount <= 0 || sample.cpuNs < previous.cpu {
		return 0, false
	}
	return float64(sample.cpuNs-previous.cpu) / 1e9 / delta * 100 / cpuCount, true
}
