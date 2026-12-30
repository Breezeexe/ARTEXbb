package codexaccount

import "crypto/rand"

const maxCancelledRuns = 1024

// Cancellations live only as long as the account revision. A late start or
// a duplicate request must not consume the cancellation for the next retry.
func (s *session) rememberCancellation(id string) {
	if len(s.cancelledRuns) >= maxCancelledRuns && !s.cancelledRuns[id] {
		// Evicting a single ID would allow its delayed POST to start. Retire
		// the entire revision instead, keeping the verified account connected.
		s.revision = rand.Text()
		s.cancelledRuns = nil
		return
	}
	if s.cancelledRuns == nil {
		s.cancelledRuns = make(map[string]bool)
	}
	s.cancelledRuns[id] = true
}

// The active operation remains the sole reader/writer of the official stream.
// An interrupt acknowledgement is not proof of cessation: consume the matching
// terminal turn notification before unsubscribing or reusing the account.
func (s *session) interruptTest() error {
	if s.lost {
		return errTransport
	}
	if s.thread == "" {
		return nil
	}
	if s.turn != "" && !s.turnDone {
		err := s.conn.call("turn/interrupt", map[string]string{"threadId": s.thread, "turnId": s.turn}, &struct{}{}, s.event)
		if err != nil && !(err == errRPC && s.turnDone) {
			return err
		}
		if s.conn.tools != nil {
			for _, m := range s.conn.tools.queued {
				if s.conn.tools.handle(s.conn, m) != nil {
					return errTransport
				}
			}
			s.conn.tools.queued = nil
		}
		for !s.turnDone {
			m, err := s.conn.next()
			if err != nil {
				return err
			}
			if m.ID != nil {
				if s.conn.tools == nil || s.conn.tools.handle(s.conn, m) != nil {
					return errTransport
				}
				continue
			}
			s.event(m)
			if s.lost {
				return errTransport
			}
		}
	}
	if err := s.conn.call("thread/unsubscribe", map[string]string{"threadId": s.thread}, &struct{}{}, s.event); err != nil || s.lost {
		return errTransport
	}
	return nil
}
