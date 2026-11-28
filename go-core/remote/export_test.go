package remote

// remoteTestOutcome exposes the private outcome shape to desktop tests.
func remoteTestOutcome(accepted bool) outcome {
	return outcome{accepted: accepted}
}
