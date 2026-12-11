package trees

import "fmt"

type Hit struct {
	PID    uint32
	PPID   uint32
	Name   string
	Path   string
	CPU    *float64
	Memory uint64
	// Zombie marks a process that has exited but has not been collected by its
	// parent. It holds no work and no session, so a cleanup tool must treat it as
	// already gone: signalling it only produces an error that looks like a
	// failed kill. Absent from the platform's snapshot means false -- "not a
	// zombie" is a fact the sampler can prove only when it can read the status.
	Zombie bool
}

type Node struct {
	PID         uint32   `json:"pid"`
	PPID        uint32   `json:"ppid"`
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	CPUPercent  *float64 `json:"cpuPercent"`
	MemoryBytes uint64   `json:"memoryBytes"`
	MemoryText  string   `json:"memoryText"`
	CPUText     string   `json:"cpuText"`
	Children    []Node   `json:"children"`
}

type Report struct {
	RootPID               uint32   `json:"rootPid"`
	TotalSubprocessCPU    *float64 `json:"totalSubprocessCpu"`
	TotalSubprocessMemory uint64   `json:"totalSubprocessMemory"`
	SubprocessCount       int      `json:"subprocessCount"`
	CPUMeasuredCount      int      `json:"cpuMeasuredCount"`
	TotalMemoryText       string   `json:"totalSubprocessMemoryText"`
	TotalCPUText          string   `json:"totalSubprocessCpuText"`
	Nodes                 []Node   `json:"nodes"`
}

func memoryText(bytes uint64) string {
	if bytes == 0 {
		return "—"
	}
	mb := float64(bytes) / (1024 * 1024)
	if mb >= 1024 {
		return fmt.Sprintf("%.1fG", mb/1024)
	}
	if mb < 1 {
		return "<1M"
	}
	return fmt.Sprintf("%dM", uint64(mb))
}

func cpuText(cpu *float64) string {
	if cpu == nil {
		return "—（本拍无差分窗口）"
	}
	if *cpu <= 0.05 {
		return "0%"
	}
	return fmt.Sprintf("%.1f%%", *cpu)
}

// Build walks the parent graph breadth-first without recursion, tolerating
// PID cycles and duplicate parents, then assembles children in reverse order.
func Build(rootPID uint32, table []Hit) Report {
	if rootPID == 0 {
		return Report{RootPID: rootPID, TotalMemoryText: memoryText(0), TotalCPUText: cpuText(nil), Nodes: []Node{}}
	}
	childrenByParent := map[uint32][]int{}
	for index, entry := range table {
		childrenByParent[entry.PPID] = append(childrenByParent[entry.PPID], index)
	}
	visited := map[uint32]bool{rootPID: true}
	totalCPU := 0.0
	measured := false
	measuredCount := 0
	totalMemory := uint64(0)
	subprocessCount := 0
	childrenOf := map[uint32][]uint32{}
	order := []int{}
	queue := []uint32{rootPID}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, index := range childrenByParent[parent] {
			child := table[index]
			if visited[child.PID] {
				continue
			}
			visited[child.PID] = true
			subprocessCount++
			totalMemory += child.Memory
			if child.CPU != nil {
				totalCPU += *child.CPU
				measured = true
				measuredCount++
			}
			childrenOf[parent] = append(childrenOf[parent], child.PID)
			order = append(order, index)
			queue = append(queue, child.PID)
		}
	}
	built := map[uint32]Node{}
	for index := len(order) - 1; index >= 0; index-- {
		child := table[order[index]]
		kids := []Node{}
		for _, pid := range childrenOf[child.PID] {
			if node, ok := built[pid]; ok {
				kids = append(kids, node)
				delete(built, pid)
			}
		}
		name := child.Name
		if name == "" {
			name = "unknown"
		}
		built[child.PID] = Node{PID: child.PID, PPID: child.PPID, Name: name, Path: child.Path, CPUPercent: child.CPU, MemoryBytes: child.Memory, MemoryText: memoryText(child.Memory), CPUText: cpuText(child.CPU), Children: kids}
	}
	nodes := []Node{}
	for _, pid := range childrenOf[rootPID] {
		if node, ok := built[pid]; ok {
			nodes = append(nodes, node)
			delete(built, pid)
		}
	}
	var total *float64
	if measured {
		value := totalCPU
		total = &value
	}
	return Report{RootPID: rootPID, TotalSubprocessCPU: total, TotalSubprocessMemory: totalMemory, SubprocessCount: subprocessCount, CPUMeasuredCount: measuredCount, TotalMemoryText: memoryText(totalMemory), TotalCPUText: cpuText(total), Nodes: nodes}
}
