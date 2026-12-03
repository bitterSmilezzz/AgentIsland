// Package messageorder holds the TASK-04 message ordering rubric as pure
// functions: a monotonic sequence sequencer with idempotent replay drop, a
// bounded gap skip, and a bounded out-of-order buffer. It owns no transport and
// no storage; callers decide when a gap window expires and feed the result.
package messageorder

import "sort"

// MaxBuffer bounds how many out-of-order messages may be retained. Without a
// cap, a sender supplying huge sequence numbers could exhaust memory.
const MaxBuffer = 200

// Message is one process message with its monotonic sequence number.
type Message struct {
	Seq     uint64
	Role    string
	Content string
}

// Intake is the outcome of one push or one gap skip.
type Intake struct {
	// Deliver is the contiguous run that may now be shown or persisted.
	Deliver []Message
	// MissingFrom and MissingTo describe a declared gap. Both zero means none.
	MissingFrom uint64
	MissingTo   uint64
}

// Sequencer reorders messages and refuses to lose or duplicate one silently.
type Sequencer struct {
	last        uint64
	initialized bool
	buffer      map[uint64]Message
}

// New returns an empty sequencer. The first message establishes the origin.
func New() *Sequencer { return &Sequencer{buffer: map[uint64]Message{}} }

// LastDelivered reports the highest sequence already handed downstream.
func (s *Sequencer) LastDelivered() uint64 { return s.last }

// Buffered reports how many out-of-order messages are held.
func (s *Sequencer) Buffered() int { return len(s.buffer) }

// Push accepts one message. A sequence at or below the delivered extent is an
// overlap and is dropped without entering the buffer, so a reconnect cannot
// produce a second copy. A sequence above last+1 waits until the hole fills.
func (s *Sequencer) Push(message Message) Intake {
	if !s.initialized {
		s.initialized = true
		s.last = message.Seq
		return Intake{Deliver: []Message{message}}
	}
	if message.Seq <= s.last {
		return Intake{}
	}
	// An already buffered sequence keeps the first copy: a later duplicate with
	// different content must not rewrite what the caller will deliver.
	if _, held := s.buffer[message.Seq]; !held {
		s.buffer[message.Seq] = message
	}
	s.evict()
	return Intake{Deliver: s.drain()}
}

// SkipGap declares the current hole abandoned and delivers from the lowest
// buffered sequence. This is the bounded way out when a message was lost across
// a disconnect: one missing item must not hang the conversation forever.
func (s *Sequencer) SkipGap() Intake {
	if len(s.buffer) == 0 {
		return Intake{}
	}
	lowest := s.lowestBuffered()
	if lowest <= s.last {
		// Unreachable through Push, which drops overlaps before buffering. The
		// guard stays as a local invariant anyway, and a test drives it directly
		// rather than pretending it is reachable from the public API.
		delete(s.buffer, lowest)
		return Intake{}
	}
	intake := Intake{MissingFrom: s.last + 1, MissingTo: lowest - 1}
	s.last = lowest
	intake.Deliver = append(intake.Deliver, s.buffer[lowest])
	delete(s.buffer, lowest)
	intake.Deliver = append(intake.Deliver, s.drain()...)
	return intake
}

func (s *Sequencer) drain() []Message {
	var out []Message
	for {
		next, ok := s.buffer[s.last+1]
		if !ok {
			return out
		}
		s.last = next.Seq
		out = append(out, next)
		delete(s.buffer, next.Seq)
	}
}

func (s *Sequencer) lowestBuffered() uint64 {
	lowest := uint64(0)
	first := true
	for seq := range s.buffer {
		if first || seq < lowest {
			lowest = seq
			first = false
		}
	}
	return lowest
}

// evict drops the farthest-future sequences first: the nearest hole is the one
// a caller is most likely still able to fill.
func (s *Sequencer) evict() {
	if len(s.buffer) <= MaxBuffer {
		return
	}
	seqs := make([]uint64, 0, len(s.buffer))
	for seq := range s.buffer {
		seqs = append(seqs, seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] > seqs[j] })
	for _, seq := range seqs[:len(s.buffer)-MaxBuffer] {
		delete(s.buffer, seq)
	}
}
