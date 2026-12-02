package uiassets

// TerminateReceipt says what a terminate request actually did.
//
// The command used to answer with nothing, which left a caller unable to tell
// "terminated" from "did not happen": a vanished process, a pid that belonged
// to another program, and a build without the hook all looked identical. The
// interface tells the user to reset a hung agent, so the answer has to say
// which of those happened.
type TerminateReceipt struct {
	// Terminated is true only when the process is confirmed gone.
	Terminated bool `json:"terminated"`
	// Reason says what happened, in words. It is never empty: a request that
	// did not terminate still owes the caller an explanation.
	Reason string `json:"reason"`
}
