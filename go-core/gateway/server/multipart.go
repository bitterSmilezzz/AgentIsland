package server

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/textproto"
	"strings"

	"agentisland.local/core/redact"
)

// multipartRewrite is one rewritten multipart request body, already rebuilt into
// bytes the upstream can read.
//
// Multipart is parsed and re-serialised rather than forwarded verbatim for one
// reason: a text field such as prompt or a speaker name carries the same
// personal data a JSON body carries, and forwarding the raw body would send that
// data upstream while the JSON path redacts it. Parsing keeps the promise to one
// implementation instead of two that can drift.
//
// Opaque parts — the audio file, the image, the mask — are copied byte for byte.
// Redaction rewrites text; a file's bytes are not text, and pretending to redact
// them would either corrupt the media or claim a guarantee this build cannot
// keep. The boundary is stated here rather than left to be discovered: text
// parts are rewritten, opaque parts pass through unchanged, and the result
// reports how many of each so a caller can say what happened without keeping the
// values.
type multipartRewrite struct {
	// Body is the rebuilt request body.
	Body []byte
	// ContentType is the rebuilt Content-Type, boundary included.
	ContentType string
	// Rewritten counts the text parts whose bytes changed.
	Rewritten int
	// Opaque counts the parts copied verbatim.
	Opaque int
	// FieldNames lists the rewritten text field names, never their values.
	FieldNames []string
	// Placeholders is the mapping this request produced, used to restore its
	// own reply and never logged.
	Placeholders map[string]string
}

// errMultipart is a request body this gateway could not take apart. It is
// refused rather than forwarded: bytes the gateway can neither redact nor
// describe have no business going upstream.
type errMultipart string

func (e errMultipart) Error() string { return string(e) }

const (
	ErrMultipartBoundary  errMultipart = "multipart request has no usable boundary"
	ErrMultipartMalformed errMultipart = "multipart request body is malformed"
)

// partTransform rewrites one text part. field is the form field name, text is
// the part's bytes. The returned spans are the placeholders the rewrite
// produced; an empty span list means nothing changed and the caller writes the
// original bytes back rather than a re-encoded equivalent.
//
// The model is rewritten through the same function as the redaction so one pass
// covers both: a second pass would have to re-parse the body and could disagree
// with the first about which parts are text.
type partTransform func(field, text string) (string, []redact.Match)

// rewriteMultipart reads one multipart body, rewrites every text part through
// transform and rebuilds the body around the same boundary.
//
// A part is opaque when it declares a filename or a non-text content type:
// those are the two ways a client says "these bytes are a file". Guessing from
// size or from a field name would misfire on a provider that names its audio
// field "file" but sends plain text.
func rewriteMultipart(body []byte, contentType string, transform partTransform) (*multipartRewrite, error) {
	boundary, ok := multipartBoundary(contentType)
	if !ok {
		return nil, ErrMultipartBoundary
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	out := &multipartRewrite{Placeholders: map[string]string{}}
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, ErrMultipartMalformed
		}
		err = copyPart(writer, part, out, transform)
		part.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	out.Body = buf.Bytes()
	out.ContentType = writer.FormDataContentType()
	return out, nil
}

// multipartBoundary extracts the boundary parameter. A body without one cannot
// be parsed, and answering with a guess would either drop parts or merge two of
// them into one.
func multipartBoundary(contentType string) (string, bool) {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		return "", false
	}
	boundary := params["boundary"]
	if boundary == "" {
		return "", false
	}
	return boundary, true
}

// copyPart copies one part into the rebuilt body, rewriting only text.
//
// Headers travel as they arrived, including Content-Disposition with the
// client's filename: renaming a part would change what the upstream believes it
// received, and a transcription's format detection depends on that filename's
// extension.
func copyPart(writer *multipart.Writer, part *multipart.Part, out *multipartRewrite, transform partTransform) error {
	header := textproto.MIMEHeader{}
	for key, values := range part.Header {
		header[key] = values
	}
	dst, err := writer.CreatePart(header)
	if err != nil {
		return err
	}
	if part.FileName() != "" || !isTextPart(part.Header.Get("Content-Type")) {
		// Opaque: the bytes are the payload, not prose.
		if _, err := io.Copy(dst, part); err != nil {
			return ErrMultipartMalformed
		}
		out.Opaque++
		return nil
	}
	raw, err := io.ReadAll(part)
	if err != nil {
		return ErrMultipartMalformed
	}
	name := part.FormName()
	rewritten, spans := transform(name, string(raw))
	if rewritten == string(raw) {
		if _, err := dst.Write(raw); err != nil {
			return err
		}
		return nil
	}
	if _, err := dst.Write([]byte(rewritten)); err != nil {
		return err
	}
	out.Rewritten++
	if name != "" {
		out.FieldNames = append(out.FieldNames, name)
	}
	for _, span := range spans {
		if span.Placeholder == "" || span.Value == "" {
			continue
		}
		out.Placeholders[span.Placeholder] = span.Value
	}
	return nil
}

// isTextPart reports whether a part holds text the redactor can rewrite. A part
// with no Content-Type is text: that is what a browser's form field sends for a
// plain input, while audio and images are always labelled with their type.
func isTextPart(contentType string) bool {
	if contentType == "" {
		return true
	}
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	return strings.HasPrefix(mediaType, "text/") || mediaType == "application/json"
}

// multipartTextPart returns one text field of a multipart body, read from the
// parsed parts rather than guessed from bytes. A missing field and an empty one
// are the same answer here; the caller decides whether that is a refusal.
func multipartTextPart(body []byte, contentType, field string) (string, bool) {
	boundary, ok := multipartBoundary(contentType)
	if !ok {
		return "", false
	}
	reader := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return "", false
		}
		if err != nil {
			return "", false
		}
		if part.FormName() != field || part.FileName() != "" || !isTextPart(part.Header.Get("Content-Type")) {
			part.Close()
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(part, 1<<12))
		part.Close()
		if err != nil {
			return "", false
		}
		return strings.TrimSpace(string(raw)), true
	}
}
