package gateway

import "testing"

// The ceilings are numbers the table states for itself, and they are the only thing
// standing between a hostile multipart upload and the gateway's memory. Only "positive"
// was asserted, so shrinking the audio ceiling from 32 MB to 1 MB kept the endpoint
// package green -- the failure showed up elsewhere, as a documentation mismatch, which
// is not the same claim. Each family's number is pinned here against the documented
// upload it has to admit (25 MB audio, 50 MB image), so a changed ceiling has to be a
// deliberate edit of this list.
func TestMediaEndpointCeilingsMatchTheUploadsTheyMustAdmit(t *testing.T) {
	const (
		mb              int64 = 1 << 20
		documentedAudio       = 25 * mb
		documentedImage       = 50 * mb
	)
	expected := map[Endpoint]struct {
		request int64
		reply   int64
		why     string
	}{
		EndpointImagesGenerations:   {request: 16 * mb, reply: 32 * mb, why: "text conversation fields around a generated image"},
		EndpointEmbeddings:          {request: 16 * mb, reply: 32 * mb, why: "text batch in, vectors out"},
		EndpointAudioSpeech:         {request: 16 * mb, reply: 32 * mb, why: "text in, audio bytes out"},
		EndpointImagesEdits:         {request: 64 * mb, reply: 32 * mb, why: "one image plus the text fields around it"},
		EndpointAudioTranscriptions: {request: 32 * mb, reply: 16 * mb, why: "audio in, transcript out"},
		EndpointAudioTranslations:   {request: 32 * mb, reply: 16 * mb, why: "audio in, translation out"},
	}
	for _, spec := range AllEndpoints() {
		want, ok := expected[spec.Name]
		if !ok {
			continue
		}
		if spec.MaxRequest != want.request || spec.MaxReply != want.reply {
			t.Fatalf("%s: request=%d reply=%d, want %d/%d (%s)",
				spec.Name, spec.MaxRequest, spec.MaxReply, want.request, want.reply, want.why)
		}
	}
	// The two ceilings that must admit a documented upload: a value below the
	// documented size would refuse a valid request.
	for _, spec := range AllEndpoints() {
		switch spec.Name {
		case EndpointAudioTranscriptions, EndpointAudioTranslations:
			if spec.MaxRequest < documentedAudio {
				t.Fatalf("%s: a %d byte ceiling cannot admit the documented 25 MB audio upload", spec.Name, spec.MaxRequest)
			}
		case EndpointImagesEdits:
			if spec.MaxRequest < documentedImage {
				t.Fatalf("%s: a %d byte ceiling cannot admit the documented 50 MB image", spec.Name, spec.MaxRequest)
			}
		}
	}
}
