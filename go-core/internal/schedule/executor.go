package schedule

// Outcome is the executor's report for one attempt. Succeeded must mean the
// work actually happened. There is no product decision yet about what a
// scheduled task runs, so the default reports NotConfigured instead of
// pretending success or failing into a retry loop.
type Outcome uint8

const (
	Succeeded Outcome = iota
	Failed
	NotConfigured
)

type Executor interface {
	Execute(taskID, spec string) Outcome
}

type NoExecutor struct{}

func (NoExecutor) Execute(string, string) Outcome { return NotConfigured }

func followUp(outcome Outcome) FollowUp {
	switch outcome {
	case Succeeded:
		return Finish
	case Failed:
		return Fail
	default:
		return Abandon
	}
}
