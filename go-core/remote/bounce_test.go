package remote

import (
	"net/textproto"
	"strings"
	"testing"
)

// TestBounceIsARecipientVerdictNotATransportFailure pins where the bounce line is
// drawn: a 5xx at RCPT refused this address, while a 5xx at DATA refused this
// message. Both are permanent, only the first is a bounce, and the operator fixes
// them differently.
func TestBounceIsARecipientVerdictNotATransportFailure(t *testing.T) {
	cases := []struct {
		stage smtpStage
		code  int
		want  bool
	}{
		{smtpStageRecipient, 550, true},
		{smtpStageRecipient, 551, true},
		{smtpStageContent, 554, false},
		{smtpStageRecipient, 450, false},
		{smtpStageSender, 552, false},
	}
	for _, c := range cases {
		out := smtpFailure(c.stage, &textproto.Error{Code: c.code})
		if c.want && !out.bounced {
			t.Errorf("%s %d must be a bounce", c.stage, c.code)
		}
		if !c.want && out.bounced {
			t.Errorf("%s %d must not be a bounce", c.stage, c.code)
		}
	}
}

// TestDeliveryLabelsNeverClaimDelivery pins the wording the operator reads. No
// part of this build can observe delivery, so no label may say a message arrived.
func TestDeliveryLabelsNeverClaimDelivery(t *testing.T) {
	for _, state := range []DeliveryState{DeliveryUnknown, DeliveryAccepted, DeliveryBounced, DeliveryUnconfirmed} {
		label := state.Label()
		if label == "" {
			t.Errorf("%v must have a label", state)
		}
		for _, forbidden := range []string{"已送达", "已到达", "送达成功"} {
			if strings.Contains(label, forbidden) {
				t.Errorf("%s claims delivery: %q", state, label)
			}
		}
	}
}
