package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"agentisland.local/core/gateway"
	"agentisland.local/core/gateway/convert"
	"agentisland.local/core/gateway/ledger"
)

const maxSSEEvent = 1 << 20

var (
	errStreamDone     = errors.New("stream done")
	errStreamWrite    = errors.New("stream write failed")
	errStreamUpstream = errors.New("upstream stream failed")
)

type sseEvent struct {
	wire     []byte
	data     []byte
	name     string
	complete bool
}

// wireLine preserves the original line terminator. CR at the edge of a read
// might be the first half of CRLF, so wait for the next byte in that case.
func wireLine(data []byte, atEOF bool) (int, []byte, error) {
	if i := bytes.IndexAny(data, "\r\n"); i >= 0 {
		if data[i] == '\r' {
			if i+1 == len(data) && !atEOF {
				return 0, nil, nil
			}
			if i+1 < len(data) && data[i+1] == '\n' {
				i++
			}
		}
		return i + 1, data[:i+1], nil
	}
	if atEOF && len(data) > 0 {
		return len(data), data, nil
	}
	return 0, nil, nil
}

func readSSE(body io.Reader, emit func(sseEvent) error) error {
	sc := bufio.NewScanner(body)
	sc.Split(wireLine)
	sc.Buffer(make([]byte, 0, 16*1024), maxSSEEvent)
	var event sseEvent
	var hasData bool
	for sc.Scan() {
		wire := sc.Bytes()
		if len(wire) > maxSSEEvent-len(event.wire) {
			return fmt.Errorf("SSE event exceeds size limit")
		}
		line := bytes.TrimRight(wire, "\r\n")
		if len(event.wire) == 0 {
			line = bytes.TrimPrefix(line, []byte{0xef, 0xbb, 0xbf})
		}
		event.wire = append(event.wire, wire...)
		if len(line) == 0 {
			event.complete = true
			if err := emit(event); err != nil {
				return err
			}
			event = sseEvent{wire: event.wire[:0], data: event.data[:0]}
			hasData = false
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			event.name = string(value)
		case "data":
			if hasData {
				event.data = append(event.data, '\n')
			}
			event.data = append(event.data, value...)
			hasData = true
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(event.wire) != 0 {
		return emit(event)
	}
	return nil
}

// Native passthrough inspects only the control envelope. It accepts content
// extensions even when a cross-protocol adapter cannot represent them.
func nativeStreamControl(protocol gateway.Protocol, event sseEvent) (done, failed bool) {
	if !event.complete {
		return false, false
	}
	if event.name == "error" || event.name == "response.failed" {
		return false, true
	}
	if protocol == gateway.ProtocolChat && bytes.Equal(event.data, []byte("[DONE]")) {
		return true, false
	}
	var control struct {
		Type       string          `json:"type"`
		Error      json.RawMessage `json:"error"`
		Candidates []struct {
			Finish string `json:"finishReason"`
		} `json:"candidates"`
		Feedback struct {
			Block string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(event.data, &control) != nil {
		return false, false
	}
	if control.Type == "error" || control.Type == "response.failed" || (len(control.Error) != 0 && string(control.Error) != "null") {
		return false, true
	}
	switch protocol {
	case gateway.ProtocolMessages:
		return control.Type == "message_stop", false
	case gateway.ProtocolResponses:
		return control.Type == "response.completed" || control.Type == "response.incomplete", false
	case gateway.ProtocolGemini:
		if control.Feedback.Block != "" && control.Feedback.Block != "BLOCK_REASON_UNSPECIFIED" {
			return false, true
		}
		for _, candidate := range control.Candidates {
			if candidate.Finish != "" && candidate.Finish != "FINISH_REASON_UNSPECIFIED" {
				return true, false
			}
		}
	}
	return false, false
}

func flushStream(w http.ResponseWriter) {
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *Server) copySSE(w http.ResponseWriter, body io.Reader, protocol gateway.Protocol, restore *restorer) (ledger.Status, string, map[string]int64) {
	var finished bool
	var usage convert.NativeStreamUsage
	err := readSSE(body, func(event sseEvent) error {
		if event.complete && len(event.data) != 0 {
			usage.Observe(protocol, event.data)
		}
		// The frame is rewritten, not the whole event: data lines carry the
		// placeholders and every other line must keep its original bytes.
		if _, err := w.Write(restoreBytes(event.wire, restore)); err != nil {
			return errStreamWrite
		}
		flushStream(w)
		done, failed := nativeStreamControl(protocol, event)
		if failed {
			return errStreamUpstream
		}
		finished = finished || done
		if done && protocol != gateway.ProtocolGemini {
			return errStreamDone
		}
		if !event.complete {
			finished = false
		}
		return nil
	})
	counts := usageMap(usage.Usage())
	switch err {
	case errStreamUpstream:
		return ledger.StatusFailed, "stream_upstream", counts
	case errStreamWrite:
		return ledger.StatusInterrupted, "stream_write", counts
	case errStreamDone:
		return ledger.StatusOK, "", counts
	case nil:
		if finished {
			return ledger.StatusOK, "", counts
		}
		return ledger.StatusInterrupted, "stream_closed_without_done", counts
	default:
		return ledger.StatusInterrupted, "stream_read", counts
	}
}

func (s *Server) copyConvertedSSE(w http.ResponseWriter, body io.Reader, from, to gateway.Protocol, meta convert.StreamMeta, restore *restorer) (ledger.Status, string, map[string]int64) {
	parser, err := convert.NewStreamParser(to)
	if err != nil {
		return ledger.StatusFailed, "stream_parser", nil
	}
	writer, err := convert.NewStreamWriter(from, meta)
	if err != nil {
		return ledger.StatusFailed, "stream_writer", nil
	}
	var usage *convert.Usage
	writeFrames := func(frames [][]byte) error {
		for _, frame := range frames {
			if _, err := w.Write(restoreBytes(frame, restore)); err != nil {
				return errStreamWrite
			}
		}
		if len(frames) != 0 {
			flushStream(w)
		}
		return nil
	}
	incompleteFrame := false
	err = readSSE(body, func(event sseEvent) error {
		if !event.complete {
			incompleteFrame = true
			return nil
		}
		if event.name == "error" {
			return errStreamUpstream
		}
		if len(event.data) == 0 {
			return nil
		}
		deltas, err := parser.Parse(event.data)
		if err != nil {
			return err
		}
		for _, delta := range deltas {
			if delta.Usage != nil {
				if usage == nil {
					usage = &convert.Usage{}
				}
				usage.Merge(delta.Usage)
			}
			frames, err := writer.Write(delta)
			if err != nil {
				return err
			}
			if err := writeFrames(frames); err != nil {
				return err
			}
		}
		if parser.Done() && to != gateway.ProtocolGemini {
			return errStreamDone
		}
		return nil
	})
	if err == errStreamWrite {
		return ledger.StatusInterrupted, "stream_write", usageMap(usage)
	}
	if err != nil && err != errStreamDone {
		_ = writeFrames([][]byte{streamErrorFrame(from)})
		return ledger.StatusFailed, "stream_convert", usageMap(usage)
	}
	if !parser.Done() || incompleteFrame {
		return ledger.StatusInterrupted, "stream_closed_without_done", usageMap(usage)
	}
	frames, err := writer.Close()
	if err != nil {
		_ = writeFrames([][]byte{streamErrorFrame(from)})
		return ledger.StatusFailed, "stream_close", usageMap(usage)
	}
	if err := writeFrames(frames); err != nil {
		return ledger.StatusInterrupted, "stream_write", usageMap(usage)
	}
	return ledger.StatusOK, "", usageMap(usage)
}

func streamErrorFrame(protocol gateway.Protocol) []byte {
	const message = "the upstream stream could not be converted"
	switch protocol {
	case gateway.ProtocolMessages:
		return []byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"" + message + "\"}}\n\n")
	case gateway.ProtocolResponses:
		return []byte("event: error\ndata: {\"type\":\"error\",\"code\":\"upstream_error\",\"message\":\"" + message + "\",\"param\":null}\n\n")
	case gateway.ProtocolGemini:
		return []byte("data: {\"error\":{\"code\":502,\"status\":\"BAD_GATEWAY\",\"message\":\"" + message + "\"}}\n\n")
	default:
		return []byte("data: {\"error\":{\"message\":\"" + message + "\",\"type\":\"upstream_error\"}}\n\n")
	}
}

func usageMap(usage *convert.Usage) map[string]int64 {
	if usage == nil {
		return nil
	}
	out := map[string]int64{}
	// Token fields are written unless this report carries a picture count and
	// no token reading at all. That combination is an image endpoint whose
	// reply had no usage envelope: it measured pictures, not tokens, and
	// writing input:0/output:0 there would state a token measurement nobody
	// made — the same mistake as billing an unmeasured request at zero.
	tokensUnmeasured := usage.Images != 0 && usage.InputTokens == 0 && usage.OutputTokens == 0 &&
		usage.CachedInputTokens == 0 && usage.CacheWriteInputTokens == 0 && usage.ReasoningTokens == 0
	if !tokensUnmeasured {
		out["input"] = int64(usage.InputTokens)
		out["output"] = int64(usage.OutputTokens)
	}
	// A picture count is written only when one was measured: 0 pictures and
	// "this endpoint counts tokens" are different facts.
	if usage.Images != 0 {
		out["images"] = int64(usage.Images)
	}
	if usage.CachedInputTokens != 0 {
		out["cached_input"] = int64(usage.CachedInputTokens)
	}
	if usage.CacheWriteInputTokens != 0 {
		out["cache_write_input"] = int64(usage.CacheWriteInputTokens)
	}
	if usage.ReasoningTokens != 0 {
		out["reasoning"] = int64(usage.ReasoningTokens)
	}
	return out
}
