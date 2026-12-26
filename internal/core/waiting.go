package core

// Waiting is what a queue or a subscription holds at this moment, by the store
// that keeps its messages. No resource body has it: it changes with every
// message, and writing it there would make each one a change to the resource.
type Waiting struct {
	ID string `json:"id"`
	// Ready are the messages a consumer would be given now.
	Ready int `json:"ready"`
	// Held are with a consumer that has not finished, or are not due yet.
	Held int `json:"held"`
	// Dead are those set aside in the queue's own dead-letter queue. Only
	// Service Bus has one; elsewhere a dead-letter queue is a queue of its own.
	Dead int `json:"dead,omitempty"`
}
