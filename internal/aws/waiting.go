package aws

import "github.com/Asere231/nimbus/internal/core"

// QueuesNow is what every SQS queue holds, for the visualizer: the numbers
// GetQueueAttributes answers with.
func (s *Server) QueuesNow() []core.Waiting {
	out := []core.Waiting{}
	for _, q := range s.allQueues() {
		visible, inFlight, delayed := s.queues.counts(q.QueueName, q.seconds("MessageRetentionPeriod"))
		out = append(out, core.Waiting{ID: q.QueueArn, Ready: visible, Held: inFlight + delayed})
	}
	return out
}
